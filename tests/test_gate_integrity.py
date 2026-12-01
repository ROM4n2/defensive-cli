"""Regression tests for gate content binding, scope, branch, and rework integrity."""
from __future__ import annotations

import argparse
import json
import pathlib
import re
import sys
import threading
import time
from concurrent.futures import ThreadPoolExecutor

import pytest

from conftest import git, run_cli_inproc


def _read_ledger(repo: pathlib.Path) -> dict:
    return json.loads((repo / ".dfs" / "ledger.json").read_text(encoding="utf-8"))


def _write_dfs_contract(repo: pathlib.Path, spec: dict) -> pathlib.Path:
    contract = repo / ".dfs" / "contract.json"
    contract.parent.mkdir(parents=True, exist_ok=True)
    contract.write_text(json.dumps(spec), encoding="utf-8", newline="\n")
    return contract


def _passing_test_cmd() -> str:
    return f'"{sys.executable}" -c "print(\'1 passed\')"'


def _gate_content_sha(git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]) -> tuple[str, dict]:
    rc, out, err = run_cli_inproc(["-C", str(git_repo), "gate", "--milestone", "M1"], capsys)
    assert rc == 0, (out, err)
    match = re.search(r"\[GATE_PASS\].*sha=([0-9a-f]{16})", out)
    assert match is not None, out
    receipt = _read_ledger(git_repo)["milestones"][0]["gate_receipt"]
    assert f"head={receipt['head_sha'][:7]} tree={receipt['tree_sha'][:7]} sha={match.group(1)}" in out
    return match.group(1), receipt


def _assert_eval_commit_guards(git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]) -> None:
    rc_invalid, _, err_invalid = run_cli_inproc(
        ["-C", str(git_repo), "ledger", "eval-pass", "--milestone", "M1", "--verdict", "PASS", "--commit", "deadbeef123"],
        capsys,
    )
    assert rc_invalid == 1
    assert "[BLOCKED] Invalid commit reference: deadbeef123" in err_invalid

    rc_old, _, err_old = run_cli_inproc(
        ["-C", str(git_repo), "ledger", "eval-pass", "--milestone", "M1", "--verdict", "PASS", "--commit", "HEAD~1"],
        capsys,
    )
    assert rc_old == 1
    assert "does not match gated tree" in err_old

    head_tree = git(git_repo, "rev-parse", "HEAD^{tree}").stdout.strip()
    foreign = git(git_repo, "commit-tree", head_tree, "-m", "foreign commit")
    assert foreign.returncode == 0
    rc_foreign, _, err_foreign = run_cli_inproc(
        [
            "-C", str(git_repo), "ledger", "eval-pass", "--milestone", "M1",
            "--verdict", "PASS", "--commit", foreign.stdout.strip(),
        ],
        capsys,
    )
    assert rc_foreign == 1
    assert "not reachable from HEAD" in err_foreign

    rc_ok, _, _ = run_cli_inproc(
        ["-C", str(git_repo), "ledger", "eval-pass", "--milestone", "M1", "--verdict", "PASS", "--commit", "HEAD"],
        capsys,
    )
    assert rc_ok == 0
    milestone = _read_ledger(git_repo)["milestones"][0]
    assert milestone["passes"] is True
    assert milestone["eval_commit"] == git(git_repo, "rev-parse", "HEAD").stdout.strip()
    assert milestone["commit_tree"] == git(git_repo, "rev-parse", "HEAD^{tree}").stdout.strip()


def test_gate_content_sha_binds_head_tree_and_dirty_state(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    (git_repo / "mod.py").write_text("value = 0\n", encoding="utf-8", newline="\n")
    assert git(git_repo, "add", "mod.py").returncode == 0
    assert git(git_repo, "commit", "-m", "chore: add mod").returncode == 0
    assert git(git_repo, "checkout", "-b", "feat/content-sha").returncode == 0
    assert run_cli_inproc(
        [
            "-C", str(git_repo), "ledger", "init", "--milestones", "M1",
            "--branch", "feat/content-sha", "--files-allow", "mod.py", "--test-cmd", _passing_test_cmd(),
        ],
        capsys,
    )[0] == 0
    assert run_cli_inproc(["-C", str(git_repo), "ledger", "start", "--milestone", "M1"], capsys)[0] == 0

    clean_sha, clean_receipt = _gate_content_sha(git_repo, capsys)
    assert clean_receipt["dirty"] is False
    assert clean_receipt["head_sha"] == git(git_repo, "rev-parse", "HEAD").stdout.strip()
    assert clean_receipt["tree_sha"] == git(git_repo, "rev-parse", "HEAD^{tree}").stdout.strip()

    (git_repo / "mod.py").write_text("value = 1\n", encoding="utf-8", newline="\n")
    dirty_sha, dirty_receipt = _gate_content_sha(git_repo, capsys)
    assert dirty_receipt["dirty"] is True
    assert dirty_receipt["head_sha"] == clean_receipt["head_sha"]
    assert dirty_receipt["tree_sha"] == clean_receipt["tree_sha"]
    rc_dirty, _, err_dirty = run_cli_inproc(
        ["-C", str(git_repo), "ledger", "eval-pass", "--milestone", "M1", "--verdict", "PASS", "--commit", "HEAD"],
        capsys,
    )
    assert rc_dirty == 1
    assert "dirty gate receipt" in err_dirty

    assert git(git_repo, "add", "mod.py").returncode == 0
    assert git(git_repo, "commit", "-m", "feat: edit mod").returncode == 0
    committed_sha, committed_receipt = _gate_content_sha(git_repo, capsys)
    assert committed_receipt["dirty"] is False
    assert committed_receipt["head_sha"] != clean_receipt["head_sha"]
    assert committed_receipt["tree_sha"] != clean_receipt["tree_sha"]
    assert len({clean_sha, dirty_sha, committed_sha}) == 3
    assert "e3b0c44298fc1c14" not in {clean_sha, dirty_sha, committed_sha}
    _assert_eval_commit_guards(git_repo, capsys)


def test_gate_scope_checks_committed_files_and_m2_uses_new_base(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    branch = "feat/committed-scope"
    assert git(git_repo, "checkout", "-b", branch).returncode == 0
    spec = {
        "branch": branch,
        "test_cmd": _passing_test_cmd(),
        "milestones": [
            {"id": "M1", "files_allow": ["m1.py"]},
            {"id": "M2", "files_allow": ["m2.py"]},
        ],
    }
    _write_dfs_contract(git_repo, spec)
    assert run_cli_inproc(["-C", str(git_repo), "ledger", "init", "--spec-json", ".dfs/contract.json"], capsys)[0] == 0
    assert run_cli_inproc(["-C", str(git_repo), "ledger", "start", "--milestone", "M1"], capsys)[0] == 0

    (git_repo / "rogue.txt").write_text("rogue\n", encoding="utf-8", newline="\n")
    assert git(git_repo, "add", "rogue.txt").returncode == 0
    assert git(git_repo, "commit", "-m", "feat: rogue").returncode == 0
    rc, _, err = run_cli_inproc(["-C", str(git_repo), "gate", "--milestone", "M1"], capsys)
    assert rc == 2
    assert "[SCOPE_VIOLATION]" in err
    assert "rogue.txt" in err

    assert run_cli_inproc(
        ["-C", str(git_repo), "ledger", "amend-scope", "--milestone", "M1", "--add-files", "rogue.txt"], capsys
    )[0] == 0
    assert run_cli_inproc(["-C", str(git_repo), "gate", "--milestone", "M1"], capsys)[0] == 0
    assert run_cli_inproc(
        ["-C", str(git_repo), "ledger", "eval-pass", "--milestone", "M1", "--verdict", "PASS", "--commit", "HEAD"],
        capsys,
    )[0] == 0

    assert run_cli_inproc(["-C", str(git_repo), "ledger", "start", "--milestone", "M2"], capsys)[0] == 0
    data = _read_ledger(git_repo)
    assert data["milestones"][1]["base_sha"] == git(git_repo, "rev-parse", "HEAD").stdout.strip()
    rc_m2, out_m2, err_m2 = run_cli_inproc(["-C", str(git_repo), "gate", "--milestone", "M2"], capsys)
    assert rc_m2 == 0, (out_m2, err_m2)


def test_gate_and_eval_pass_enforce_declared_branch(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    branch = "feat/branch-guard"
    assert git(git_repo, "checkout", "-b", branch).returncode == 0
    assert run_cli_inproc(
        [
            "-C", str(git_repo), "ledger", "init", "--milestones", "M1",
            "--branch", branch, "--test-cmd", _passing_test_cmd(),
        ],
        capsys,
    )[0] == 0
    assert run_cli_inproc(["-C", str(git_repo), "ledger", "start", "--milestone", "M1"], capsys)[0] == 0
    assert run_cli_inproc(["-C", str(git_repo), "gate", "--milestone", "M1"], capsys)[0] == 0

    assert git(git_repo, "checkout", "-b", "feat/other").returncode == 0
    expected = "[BRANCH_MISMATCH] Ledger expects branch 'feat/branch-guard', current HEAD is 'feat/other'."
    rc_gate, _, err_gate = run_cli_inproc(["-C", str(git_repo), "gate", "--milestone", "M1"], capsys)
    assert rc_gate == 2
    assert expected in err_gate
    rc_eval, _, err_eval = run_cli_inproc(
        ["-C", str(git_repo), "ledger", "eval-pass", "--milestone", "M1", "--verdict", "PASS", "--commit", "HEAD"],
        capsys,
    )
    assert rc_eval == 2
    assert expected in err_eval
    rc_start, _, err_start = run_cli_inproc(["-C", str(git_repo), "ledger", "start", "--milestone", "M1"], capsys)
    assert rc_start == 2
    assert expected in err_start
    assert _read_ledger(git_repo)["milestones"][0]["rework_count"] == 0


@pytest.mark.parametrize("location", ["top", "milestone"])
def test_spec_json_test_cmd_is_executed_and_reported(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str], location: str
) -> None:
    branch = f"feat/spec-{location}"
    assert git(git_repo, "checkout", "-b", branch).returncode == 0
    marker = git_repo / "marker.txt"
    test_cmd = (
        f'"{sys.executable}" -c "from pathlib import Path; '
        f'Path(\'marker.txt\').write_text(\'ran\'); print(\'1 passed\')"'
    )
    gate_cmd = f'"{sys.executable}" -c "print(\'gate ran\')"'
    milestone: dict = {"id": "M1", "files_allow": []}
    spec: dict = {"branch": branch, "gate_cmd": gate_cmd, "milestones": [milestone]}
    if location == "top":
        spec["test_cmd"] = test_cmd
    else:
        milestone["test_cmd"] = test_cmd
    _write_dfs_contract(git_repo, spec)
    assert run_cli_inproc(["-C", str(git_repo), "ledger", "init", "--spec-json", ".dfs/contract.json"], capsys)[0] == 0

    ledger = _read_ledger(git_repo)
    assert ledger["gate_cmd"] == gate_cmd
    if location == "top":
        assert ledger["test_cmd"] == test_cmd
    else:
        assert ledger["milestones"][0]["test_cmd"] == test_cmd

    rc, out, err = run_cli_inproc(["-C", str(git_repo), "gate", "--milestone", "M1"], capsys)
    assert rc == 0, (out, err)
    assert marker.read_text(encoding="utf-8") == "ran"
    assert re.search(r"\[CHECK\] test_cmd \(\d+\.\d+s, exit=0\):", out)
    assert re.search(r"\[CHECK\] gate_cmd \(\d+\.\d+s, exit=0\):", out)
    assert test_cmd in out
    assert gate_cmd in out


def test_gate_warns_when_no_verification_command_is_configured(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    assert run_cli_inproc(["-C", str(git_repo), "ledger", "init", "--milestones", "M1"], capsys)[0] == 0
    rc, out, err = run_cli_inproc(["-C", str(git_repo), "gate", "--milestone", "M1"], capsys)
    assert rc == 2
    assert "[WARN] test_cmd: NOT RUN (no verification command configured)" in out + err
    assert _read_ledger(git_repo)["milestones"][0]["rework_count"] == 0


def test_repeated_scope_blocks_never_increment_rework_or_escalate(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    assert git(git_repo, "checkout", "-b", "feat/scope-rework").returncode == 0
    assert run_cli_inproc(
        [
            "-C", str(git_repo), "ledger", "init", "--milestones", "M1",
            "--branch", "feat/scope-rework", "--files-allow", "allowed.py",
            "--test-cmd", _passing_test_cmd(), "--rework-limit", "1",
        ],
        capsys,
    )[0] == 0
    assert run_cli_inproc(["-C", str(git_repo), "ledger", "start", "--milestone", "M1"], capsys)[0] == 0
    (git_repo / "rogue.txt").write_text("rogue\n", encoding="utf-8", newline="\n")
    assert git(git_repo, "add", "rogue.txt").returncode == 0
    assert git(git_repo, "commit", "-m", "feat: rogue").returncode == 0

    for _ in range(3):
        rc, out, err = run_cli_inproc(["-C", str(git_repo), "gate", "--milestone", "M1"], capsys)
        assert rc == 2
        assert "[SCOPE_VIOLATION]" in err
        assert "[ESCALATION REQUIRED]" not in out + err
        assert _read_ledger(git_repo)["milestones"][0]["rework_count"] == 0


def _init_started_gate(
    git_repo: pathlib.Path,
    capsys: pytest.CaptureFixture[str],
    *,
    branch: str,
    files_allow: str,
    test_cmd: str | None = None,
    gate_cmd: str | None = None,
    rework_limit: int = 2,
) -> None:
    assert git(git_repo, "checkout", "-b", branch).returncode == 0
    argv = [
        "-C", str(git_repo), "ledger", "init", "--milestones", "M1",
        "--branch", branch, "--files-allow", files_allow, "--rework-limit", str(rework_limit),
    ]
    if test_cmd:
        argv += ["--test-cmd", test_cmd]
    if gate_cmd:
        argv += ["--gate-cmd", gate_cmd]
    assert run_cli_inproc(argv, capsys)[0] == 0
    assert run_cli_inproc(["-C", str(git_repo), "ledger", "start", "--milestone", "M1"], capsys)[0] == 0


def test_gate_content_sha_distinguishes_lf_from_crlf(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    assert git(git_repo, "config", "core.autocrlf", "false").returncode == 0
    (git_repo / "mod.py").write_bytes(b"value = 0\n")
    assert git(git_repo, "add", "mod.py").returncode == 0
    assert git(git_repo, "commit", "-m", "chore: add mod").returncode == 0
    _init_started_gate(
        git_repo, capsys, branch="feat/crlf-sha", files_allow="mod.py", test_cmd=_passing_test_cmd()
    )

    (git_repo / "mod.py").write_bytes(b"value = 1\n")
    lf_sha, _ = _gate_content_sha(git_repo, capsys)
    (git_repo / "mod.py").write_bytes(b"value = 1\r\n")
    crlf_sha, _ = _gate_content_sha(git_repo, capsys)
    assert lf_sha != crlf_sha


def test_gate_content_sha_distinguishes_filtered_crlf_worktree_bytes(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    assert git(git_repo, "config", "core.autocrlf", "true").returncode == 0
    (git_repo / "mod.py").write_bytes(b"value = 0\n")
    assert git(git_repo, "add", "mod.py").returncode == 0
    assert git(git_repo, "commit", "-m", "chore: add mod").returncode == 0
    _init_started_gate(
        git_repo, capsys, branch="feat/autocrlf-sha", files_allow="mod.py", test_cmd=_passing_test_cmd()
    )

    lf_sha, lf_receipt = _gate_content_sha(git_repo, capsys)
    (git_repo / "mod.py").write_bytes(b"value = 0\r\n")
    crlf_sha, crlf_receipt = _gate_content_sha(git_repo, capsys)
    assert lf_receipt["dirty"] is False
    assert crlf_receipt["dirty"] is False
    assert lf_sha != crlf_sha


def test_gate_rechecks_scope_after_verification_commands(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    (git_repo / "safe.py").write_text("safe\n", encoding="utf-8", newline="\n")
    assert git(git_repo, "add", "safe.py").returncode == 0
    assert git(git_repo, "commit", "-m", "chore: add safe").returncode == 0
    create_rogue = (
        f'"{sys.executable}" -c "from pathlib import Path; '
        f'Path(\'rogue.py\').write_text(\'rogue\'); print(\'gate ran\')"'
    )
    assert git(git_repo, "checkout", "-b", "feat/post-check-scope").returncode == 0
    assert run_cli_inproc(
        [
            "-C", str(git_repo), "ledger", "init", "--milestones", "M1",
            "--branch", "feat/post-check-scope", "--files-allow", "safe.py",
            "--test-cmd", _passing_test_cmd(), "--gate-cmd", create_rogue,
            "--no-eval-required", "--rework-limit", "1",
        ],
        capsys,
    )[0] == 0
    assert run_cli_inproc(["-C", str(git_repo), "ledger", "start", "--milestone", "M1"], capsys)[0] == 0

    rc, out, err = run_cli_inproc(
        ["-C", str(git_repo), "gate", "--milestone", "M1", "--auto-complete"], capsys
    )
    assert rc == 2, (out, err)
    assert "[SCOPE_VIOLATION]" in err
    assert "rogue.py" in err
    item = _read_ledger(git_repo)["milestones"][0]
    assert item["passes"] is False
    assert item["status"] == "in_progress"
    assert item["rework_count"] == 0
    assert "[ESCALATION REQUIRED]" not in out + err


def test_concurrent_gate_failures_preserve_each_rework_increment(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str], monkeypatch: pytest.MonkeyPatch
) -> None:
    from dfs_cli.ledger import gate as gate_mod

    _init_started_gate(
        git_repo, capsys, branch="feat/concurrent-rework", files_allow="safe.py",
        test_cmd=f'"{sys.executable}" -c "import sys; sys.exit(1)"', rework_limit=2,
    )
    data = _read_ledger(git_repo)
    stale_data = json.loads(json.dumps(data))
    stale_item = stale_data["milestones"][0]
    original_bump = gate_mod._bump_rework_and_code

    def slow_bump(current_data: dict, item: dict) -> int:
        time.sleep(0.05)
        return original_bump(current_data, item)

    monkeypatch.setattr(gate_mod, "_bump_rework_and_code", slow_bump)

    def fail_once(_: int) -> int:
        local_data = json.loads(json.dumps(stale_data))
        local_item = local_data["milestones"][0]
        return gate_mod._record_gate_failure(
            git_repo, local_item, "false", 1, "abc", "failed"
        )

    with ThreadPoolExecutor(max_workers=2) as pool:
        results = list(pool.map(fail_once, range(2)))
    assert sorted(results) == [1, 3]
    assert _read_ledger(git_repo)["milestones"][0]["rework_count"] == 2


def test_eval_pass_requires_commit_even_after_clean_gate(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    _init_started_gate(
        git_repo, capsys, branch="feat/eval-requires-commit", files_allow="safe.py",
        test_cmd=_passing_test_cmd(),
    )
    assert run_cli_inproc(["-C", str(git_repo), "gate", "--milestone", "M1"], capsys)[0] == 0
    (git_repo / "safe.py").write_text("changed\n", encoding="utf-8", newline="\n")
    rc, _, err = run_cli_inproc(
        ["-C", str(git_repo), "ledger", "eval-pass", "--milestone", "M1", "--verdict", "PASS"],
        capsys,
    )
    assert rc == 1
    assert "PASS requires --commit" in err
    assert _read_ledger(git_repo)["milestones"][0]["passes"] is False


def test_failed_regate_restores_in_progress_and_clears_eval_state(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str], monkeypatch: pytest.MonkeyPatch
) -> None:
    from dfs_cli.ledger import gate as gate_mod

    _init_started_gate(
        git_repo, capsys, branch="feat/failed-regate", files_allow="safe.py",
        test_cmd=_passing_test_cmd(),
    )
    assert run_cli_inproc(["-C", str(git_repo), "gate", "--milestone", "M1"], capsys)[0] == 0
    assert run_cli_inproc(
        ["-C", str(git_repo), "ledger", "eval-pass", "--milestone", "M1", "--verdict", "PASS", "--commit", "HEAD"],
        capsys,
    )[0] == 0

    def fail_check(cmd: str, workdir: pathlib.Path) -> dict:
        return {
            "cmd": cmd, "exit_code": 1, "duration_ms": 1,
            "output_sha256": "failed", "summary": "failed", "raw_output": "failed",
        }

    monkeypatch.setattr(gate_mod, "_run_shell_gate", fail_check)
    rc, _, _ = run_cli_inproc(["-C", str(git_repo), "gate", "--milestone", "M1"], capsys)
    assert rc == 1
    ledger = _read_ledger(git_repo)
    item = ledger["milestones"][0]
    assert item["passes"] is False
    assert item["status"] == "in_progress"
    assert item["eval_verdict"] is None
    assert item["commit_hash"] is None
    assert item["eval_commit"] is None
    assert item["commit_tree"] is None
    assert ledger["active_milestone_id"] == "M1"
    assert run_cli_inproc(["-C", str(git_repo), "verify-stop"], capsys)[0] == 2


@pytest.mark.parametrize("rename_state", ["committed", "staged"])
def test_gate_scope_checks_both_sides_of_rename(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str], rename_state: str
) -> None:
    (git_repo / "rogue.py").write_text("rogue\n", encoding="utf-8", newline="\n")
    assert git(git_repo, "add", "rogue.py").returncode == 0
    assert git(git_repo, "commit", "-m", "chore: add rogue").returncode == 0
    _init_started_gate(
        git_repo, capsys, branch=f"feat/rename-{rename_state}", files_allow="allowed.py",
        test_cmd=_passing_test_cmd(),
    )
    assert git(git_repo, "mv", "rogue.py", "allowed.py").returncode == 0
    if rename_state == "committed":
        assert git(git_repo, "commit", "-m", "feat: rename rogue").returncode == 0

    rc, _, err = run_cli_inproc(["-C", str(git_repo), "gate", "--milestone", "M1"], capsys)
    assert rc == 2
    assert "[SCOPE_VIOLATION]" in err
    assert "rogue.py" in err
    assert _read_ledger(git_repo)["milestones"][0]["rework_count"] == 0


def test_eval_pass_cannot_overwrite_concurrent_gate_failure(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str], monkeypatch: pytest.MonkeyPatch
) -> None:
    from dfs_cli.ledger import commands as commands_mod
    from dfs_cli.ledger import gate as gate_mod

    _init_started_gate(
        git_repo, capsys, branch="feat/eval-pass-race", files_allow="safe.py",
        test_cmd=_passing_test_cmd(),
    )
    assert run_cli_inproc(["-C", str(git_repo), "gate", "--milestone", "M1"], capsys)[0] == 0
    stale = _read_ledger(git_repo)
    eval_loaded = threading.Event()
    failure_saved = threading.Event()
    original_load = commands_mod.load_ledger
    first_load = True

    def coordinated_load(workdir: pathlib.Path):
        nonlocal first_load
        loaded = original_load(workdir)
        if first_load:
            first_load = False
            eval_loaded.set()
            assert failure_saved.wait(timeout=5)
        return loaded

    monkeypatch.setattr(commands_mod, "load_ledger", coordinated_load)
    args = argparse.Namespace(
        milestone="M1", verdict="PASS", commit="HEAD",
        workdir=str(git_repo), global_cwd=None,
    )
    with ThreadPoolExecutor(max_workers=1) as pool:
        future = pool.submit(commands_mod.cmd_eval_pass, args)
        assert eval_loaded.wait(timeout=5)
        failed_item = json.loads(json.dumps(stale["milestones"][0]))
        assert gate_mod._record_gate_failure(
            git_repo, failed_item, "false", 1, "failed", "failed"
        ) == 1
        failure_saved.set()
        assert future.result(timeout=5) == 1

    ledger = _read_ledger(git_repo)
    item = ledger["milestones"][0]
    assert item["passes"] is False
    assert item["status"] == "in_progress"
    assert item["rework_count"] == 1
    assert item["gate_receipt"]["passed"] is False
    assert ledger["active_milestone_id"] == "M1"


def test_successful_gate_preserves_concurrent_failure_increment(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str], monkeypatch: pytest.MonkeyPatch
) -> None:
    from dfs_cli.ledger import gate as gate_mod

    _init_started_gate(
        git_repo, capsys, branch="feat/concurrent-pass-fail", files_allow="",
        test_cmd=_passing_test_cmd(),
    )
    barrier = threading.Barrier(2)
    failure_saved = threading.Event()
    original_record = gate_mod._record_gate_failure

    def record_and_signal(*args) -> int:
        result = original_record(*args)
        failure_saved.set()
        return result

    def interleaved_check(cmd: str, workdir: pathlib.Path) -> dict:
        barrier.wait(timeout=5)
        if threading.current_thread().name.endswith("_0"):
            return {
                "cmd": cmd, "exit_code": 1, "duration_ms": 1,
                "output_sha256": "failed", "summary": "failed", "raw_output": "failed",
            }
        assert failure_saved.wait(timeout=5)
        return {
            "cmd": cmd, "exit_code": 0, "duration_ms": 1,
            "output_sha256": "passed", "summary": "1 passed", "raw_output": "1 passed",
        }

    monkeypatch.setattr(gate_mod, "_record_gate_failure", record_and_signal)
    monkeypatch.setattr(gate_mod, "_run_shell_gate", interleaved_check)
    args = argparse.Namespace(
        milestone="M1", auto_complete=False, workdir=str(git_repo), global_cwd=None
    )
    with ThreadPoolExecutor(max_workers=2) as pool:
        results = list(pool.map(lambda _: gate_mod.cmd_gate(args), range(2)))
    assert sorted(results) == [0, 1]
    item = _read_ledger(git_repo)["milestones"][0]
    assert item["rework_count"] == 1
    assert item["passes"] is False
    assert item["status"] == "in_progress"
    assert item["gate_receipt"]["passed"] is True


def test_regate_clears_stale_eval_commit_metadata(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    _init_started_gate(
        git_repo, capsys, branch="feat/regate-metadata", files_allow="safe.py",
        test_cmd=_passing_test_cmd(),
    )
    assert run_cli_inproc(["-C", str(git_repo), "gate", "--milestone", "M1"], capsys)[0] == 0
    assert run_cli_inproc(
        ["-C", str(git_repo), "ledger", "eval-pass", "--milestone", "M1", "--verdict", "PASS", "--commit", "HEAD"],
        capsys,
    )[0] == 0
    assert run_cli_inproc(["-C", str(git_repo), "gate", "--milestone", "M1"], capsys)[0] == 0
    item = _read_ledger(git_repo)["milestones"][0]
    assert item["commit_hash"] is None
    assert item["eval_commit"] is None
    assert item["commit_tree"] is None


def test_gate_scope_does_not_normalize_away_leading_space(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    _init_started_gate(
        git_repo, capsys, branch="feat/space-scope", files_allow="safe.py", test_cmd=_passing_test_cmd()
    )
    disguised = git_repo / " .dfs"
    disguised.mkdir()
    (disguised / "evil.py").write_text("evil\n", encoding="utf-8", newline="\n")
    rc, _, err = run_cli_inproc(["-C", str(git_repo), "gate", "--milestone", "M1"], capsys)
    assert rc == 2
    assert "[SCOPE_VIOLATION]" in err
    assert " .dfs/evil.py" in err


@pytest.mark.parametrize("missing_field", ["dirty", "tree_sha", "content_sha"])
def test_eval_pass_rejects_legacy_receipt_without_content_binding(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str], missing_field: str
) -> None:
    _init_started_gate(
        git_repo, capsys, branch="feat/legacy-receipt", files_allow="safe.py", test_cmd=_passing_test_cmd()
    )
    assert run_cli_inproc(["-C", str(git_repo), "gate", "--milestone", "M1"], capsys)[0] == 0
    ledger = _read_ledger(git_repo)
    receipt = ledger["milestones"][0]["gate_receipt"]
    receipt.pop(missing_field)
    (git_repo / ".dfs" / "ledger.json").write_text(json.dumps(ledger), encoding="utf-8", newline="\n")
    rc, _, err = run_cli_inproc(
        ["-C", str(git_repo), "ledger", "eval-pass", "--milestone", "M1", "--verdict", "PASS", "--commit", "HEAD"],
        capsys,
    )
    assert rc == 1
    expected = {
        "dirty": "missing content binding",
        "tree_sha": "missing a valid tree_sha",
        "content_sha": "missing a valid content_sha",
    }
    assert expected[missing_field] in err
    assert _read_ledger(git_repo)["milestones"][0]["passes"] is False


def test_gate_rechecks_branch_after_verification(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str], monkeypatch: pytest.MonkeyPatch
) -> None:
    from dfs_cli.ledger import gate as gate_mod

    _init_started_gate(
        git_repo, capsys, branch="feat/original", files_allow="safe.py", test_cmd=_passing_test_cmd()
    )
    original = gate_mod._run_shell_gate

    def switch_branch_after_check(cmd: str, workdir: pathlib.Path) -> dict:
        result = original(cmd, workdir)
        assert git(workdir, "checkout", "-b", "feat/switched").returncode == 0
        return result

    monkeypatch.setattr(gate_mod, "_run_shell_gate", switch_branch_after_check)
    rc, _, err = run_cli_inproc(["-C", str(git_repo), "gate", "--milestone", "M1"], capsys)
    assert rc == 2
    assert "[BRANCH_MISMATCH]" in err
    ledger = _read_ledger(git_repo)
    assert ledger["branch"] == "feat/original"
    assert ledger["milestones"][0]["rework_count"] == 0


def test_gate_receipt_binds_state_after_verification_mutates_worktree(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    (git_repo / "safe.py").write_text("safe\n", encoding="utf-8", newline="\n")
    assert git(git_repo, "add", "safe.py").returncode == 0
    assert git(git_repo, "commit", "-m", "chore: add safe").returncode == 0
    mutate_cmd = (
        f'"{sys.executable}" -c "from pathlib import Path; '
        f'Path(\'safe.py\').write_text(\'changed\'); print(\'gate ran\')"'
    )
    _init_started_gate(
        git_repo,
        capsys,
        branch="feat/post-check-state",
        files_allow="safe.py",
        test_cmd=_passing_test_cmd(),
        gate_cmd=mutate_cmd,
    )
    rc, _, err = run_cli_inproc(["-C", str(git_repo), "gate", "--milestone", "M1"], capsys)
    assert rc == 0, err
    assert _read_ledger(git_repo)["milestones"][0]["gate_receipt"]["dirty"] is True
    rc_eval, _, err_eval = run_cli_inproc(
        ["-C", str(git_repo), "ledger", "eval-pass", "--milestone", "M1", "--verdict", "PASS", "--commit", "HEAD"],
        capsys,
    )
    assert rc_eval == 1
    assert "dirty gate receipt" in err_eval
