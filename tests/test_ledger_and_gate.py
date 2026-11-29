"""Tests for `.dfs/ledger.json`, `dfs-cli gate` (including exit 3 escalation), and `verify-stop`."""
from __future__ import annotations

import io
import json
import pathlib
import re
import sys

import pytest

from conftest import git, init_git_repo, run_cli_inproc


def test_ledger_init_uses_private_dfs_path(git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]) -> None:
    rc, out, _ = run_cli_inproc(
        [
            "-C", str(git_repo), "ledger", "init",
            "--milestones", "M1,M2",
            "--branch", "feat/demo",
            "--files-allow", "app.py",
            "--test-cmd", f'"{sys.executable}" -c "print(\'1 passed\')"',
        ],
        capsys,
    )
    assert rc == 0
    assert ".dfs/ledger.json" in out
    assert (git_repo / ".dfs" / "ledger.json").is_file()
    assert not (git_repo / ".vault-exec-ledger.json").exists()  # dfs-leak-ignore

    # Refuses overwrite without --force when pending milestones exist
    rc2, _, err2 = run_cli_inproc(["-C", str(git_repo), "ledger", "init", "--milestones", "M3"], capsys)
    assert rc2 == 1
    assert "--force" in err2
    assert "dfs-cli ledger close" in err2
    # Refusal must not destroy or archive the active ledger
    kept = json.loads((git_repo / ".dfs" / "ledger.json").read_text(encoding="utf-8"))
    assert [m["id"] for m in kept["milestones"]] == ["M1", "M2"]
    assert not (git_repo / ".dfs" / "archive").exists()


def test_start_enforces_branch_isolation(git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]) -> None:
    run_cli_inproc(
        ["-C", str(git_repo), "ledger", "init", "--milestones", "M1", "--branch", "feat/isolated"],
        capsys,
    )
    rc, _, err = run_cli_inproc(["-C", str(git_repo), "ledger", "start", "--milestone", "M1"], capsys)
    assert rc == 1
    assert "BRANCH_ISOLATION" in err

    assert git(git_repo, "checkout", "-b", "feat/isolated").returncode == 0
    rc2, out2, _ = run_cli_inproc(["-C", str(git_repo), "ledger", "start", "--milestone", "M1"], capsys)
    assert rc2 == 0
    assert "Started 'M1'" in out2


def test_gate_rework_escalation_exit_3_and_banner(git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]) -> None:
    assert git(git_repo, "checkout", "-b", "feat/esc").returncode == 0
    fail_cmd = f'"{sys.executable}" -c "import sys; sys.exit(1)"'
    run_cli_inproc(
        [
            "-C", str(git_repo), "ledger", "init",
            "--milestones", "M1",
            "--branch", "feat/esc",
            "--test-cmd", fail_cmd,
        ],
        capsys,
    )
    run_cli_inproc(["-C", str(git_repo), "ledger", "start", "--milestone", "M1"], capsys)

    # First failure -> exit 1 (rework_count = 1)
    rc1, out1, _ = run_cli_inproc(["-C", str(git_repo), "gate", "--milestone", "M1"], capsys)
    assert rc1 == 1
    assert "[ESCALATION REQUIRED]" not in out1

    # Second failure -> exit 3 + exact unmistakable escalation banner on stdout
    rc2, out2, _ = run_cli_inproc(["-C", str(git_repo), "gate", "--milestone", "M1"], capsys)
    assert rc2 == 3
    expected_banner = (
        "[ESCALATION REQUIRED] rework_count=2 on M1. Stop single-thread patching immediately. "
        "Read dfs-exec/references/orchestrate.md and isolate via a fresh subagent."
    )
    assert expected_banner in out2


def test_gate_scope_violation_and_amend_scope(git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]) -> None:
    assert git(git_repo, "checkout", "-b", "feat/scope").returncode == 0
    pass_cmd = f'"{sys.executable}" -c "print(\'Ran 2 tests\\n\\nOK\')"'
    run_cli_inproc(
        [
            "-C", str(git_repo), "ledger", "init",
            "--milestones", "M1",
            "--branch", "feat/scope",
            "--files-allow", "allowed.py",
            "--test-cmd", pass_cmd,
        ],
        capsys,
    )
    (git_repo / "outside.py").write_text("x = 1\n", encoding="utf-8")
    rc, _, err = run_cli_inproc(["-C", str(git_repo), "gate", "--milestone", "M1"], capsys)
    assert rc == 1
    assert "SCOPE_VIOLATION" in err

    rc_am, _, _ = run_cli_inproc(
        ["-C", str(git_repo), "ledger", "amend-scope", "--milestone", "M1", "--add-files", "outside.py"],
        capsys,
    )
    assert rc_am == 0
    rc_ok, out_ok, _ = run_cli_inproc(["-C", str(git_repo), "gate", "--milestone", "M1"], capsys)
    assert rc_ok == 0
    assert "[GATE_PASS]" in out_ok


def test_gate_rejects_vacuous_test_output(git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]) -> None:
    vacuous_cmd = f'"{sys.executable}" -c "print(\'Ran 0 tests\\n\\nOK\')"'
    run_cli_inproc(
        ["-C", str(git_repo), "ledger", "init", "--milestones", "M1", "--test-cmd", vacuous_cmd],
        capsys,
    )
    rc, _, err = run_cli_inproc(["-C", str(git_repo), "gate", "--milestone", "M1"], capsys)
    assert rc == 1
    assert "VACUOUS_TEST_FAIL" in err


def test_eval_pass_pause_resume_and_verify_stop(git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]) -> None:
    spec = {
        "branch": "feat/flow",
        "rework_limit": 2,
        "milestones": [
            {
                "id": "M1",
                "files_allow": ["mod.py"],
                "test_cmd": f'"{sys.executable}" -c "print(\'3 passed\')"',
                "eval_required": True,
            }
        ],
    }
    (git_repo / "contract.json").write_text(json.dumps(spec), encoding="utf-8")
    assert git(git_repo, "checkout", "-b", "feat/flow").returncode == 0
    assert run_cli_inproc(["-C", str(git_repo), "ledger", "init", "--spec-json", "contract.json"], capsys)[0] == 0

    # Clean pending tree -> verify-stop exit 0
    assert run_cli_inproc(["-C", str(git_repo), "verify-stop"], capsys)[0] == 0

    # Start milestone -> verify-stop blocks with exit 2 (or 1 under --ci)
    assert run_cli_inproc(["-C", str(git_repo), "ledger", "start", "--milestone", "M1"], capsys)[0] == 0
    assert run_cli_inproc(["-C", str(git_repo), "verify-stop"], capsys)[0] == 2
    assert run_cli_inproc(["-C", str(git_repo), "verify-stop", "--ci"], capsys)[0] == 1

    # Pause -> verify-stop exits 0 cleanly
    assert run_cli_inproc(["-C", str(git_repo), "ledger", "pause", "--reason", "waiting review"], capsys)[0] == 0
    assert run_cli_inproc(["-C", str(git_repo), "verify-stop"], capsys)[0] == 0
    rc_res, out_res, _ = run_cli_inproc(["-C", str(git_repo), "ledger", "resume"], capsys)
    assert rc_res == 0
    assert "waiting review" in out_res

    # eval-pass refuses before gate passes
    rc_ev_fail, _, _ = run_cli_inproc(
        ["-C", str(git_repo), "ledger", "eval-pass", "--milestone", "M1", "--verdict", "PASS"],
        capsys,
    )
    assert rc_ev_fail == 1

    # Gate pass -> eval-pass -> verify-stop exits 0
    assert run_cli_inproc(["-C", str(git_repo), "gate", "--milestone", "M1"], capsys)[0] == 0
    assert (
        run_cli_inproc(
            ["-C", str(git_repo), "ledger", "eval-pass", "--milestone", "M1", "--verdict", "PASS", "--commit", "abc1234"],
            capsys,
        )[0]
        == 0
    )
    assert run_cli_inproc(["-C", str(git_repo), "verify-stop"], capsys)[0] == 0

    # Corrupt ledger -> fail-closed exit 2
    (git_repo / ".dfs" / "ledger.json").write_text("{corrupt", encoding="utf-8")
    assert run_cli_inproc(["-C", str(git_repo), "verify-stop"], capsys)[0] == 2
    assert run_cli_inproc(["-C", str(git_repo), "ledger", "reset"], capsys)[0] == 0
    assert not (git_repo / ".dfs" / "ledger.json").exists()


def _init_passed_ledger(git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str], branch: str = "feat/drift") -> None:
    assert git(git_repo, "checkout", "-b", branch).returncode == 0
    pass_cmd = f'"{sys.executable}" -c "print(\'1 passed\')"'
    assert run_cli_inproc(
        ["-C", str(git_repo), "ledger", "init", "--milestones", "M1", "--branch", branch, "--test-cmd", pass_cmd],
        capsys,
    )[0] == 0
    assert run_cli_inproc(["-C", str(git_repo), "ledger", "start", "--milestone", "M1"], capsys)[0] == 0
    assert run_cli_inproc(["-C", str(git_repo), "gate", "--milestone", "M1"], capsys)[0] == 0
    assert run_cli_inproc(
        ["-C", str(git_repo), "ledger", "eval-pass", "--milestone", "M1", "--verdict", "PASS"],
        capsys,
    )[0] == 0


def test_verify_stop_hook_active_loop_guard(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str], monkeypatch: pytest.MonkeyPatch
) -> None:
    assert run_cli_inproc(["-C", str(git_repo), "ledger", "init", "--milestones", "M1"], capsys)[0] == 0
    assert run_cli_inproc(["-C", str(git_repo), "ledger", "start", "--milestone", "M1"], capsys)[0] == 0
    monkeypatch.setattr(sys, "stdin", io.StringIO('{"stop_hook_active": true}'))
    assert run_cli_inproc(["-C", str(git_repo), "verify-stop"], capsys)[0] == 2
    rc, _, _ = run_cli_inproc(["-C", str(git_repo), "verify-stop", "--hook-stdin"], capsys)
    assert rc == 0


def test_verify_stop_post_ledger_drift_and_close(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    _init_passed_ledger(git_repo, capsys, branch="feat/drift")

    # 1 file changed -> Trivial Fast-Path allowed (exit 0)
    (git_repo / "one.py").write_text("x = 1\n", encoding="utf-8")
    assert run_cli_inproc(["-C", str(git_repo), "verify-stop"], capsys)[0] == 0

    # 2+ files changed on same branch -> blocked (exit 2)
    (git_repo / "two.py").write_text("y = 2\n", encoding="utf-8")
    rc_blk, _, err_blk = run_cli_inproc(["-C", str(git_repo), "verify-stop"], capsys)
    assert rc_blk == 2
    assert "[STOP BLOCKED]" in err_blk
    assert "2 files changed" in err_blk
    assert "dfs-cli ledger close" in err_blk

    # Different branch -> stale ledger must not false-block (exit 0)
    assert git(git_repo, "checkout", "-b", "feat/other").returncode == 0
    assert run_cli_inproc(["-C", str(git_repo), "verify-stop"], capsys)[0] == 0

    # Back on ledger branch -> close seals ledger so verify-stop exits 0
    assert git(git_repo, "checkout", "feat/drift").returncode == 0
    rc_cl, out_cl, _ = run_cli_inproc(["-C", str(git_repo), "ledger", "close"], capsys)
    assert rc_cl == 0
    assert "status=closed" in out_cl
    assert run_cli_inproc(["-C", str(git_repo), "verify-stop"], capsys)[0] == 0


def _archives(repo: pathlib.Path) -> list[pathlib.Path]:
    return sorted((repo / ".dfs" / "archive").glob("ledger-*.json"))


def test_ledger_init_archives_closed_ledger(git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]) -> None:
    assert run_cli_inproc(
        ["-C", str(git_repo), "ledger", "init", "--milestones", "M1", "--branch", "feat/old"], capsys
    )[0] == 0
    assert run_cli_inproc(["-C", str(git_repo), "ledger", "close"], capsys)[0] == 0

    rc, out, err = run_cli_inproc(["-C", str(git_repo), "ledger", "init", "--milestones", "M2"], capsys)
    assert rc == 0, err
    assert "[ARCHIVED] .dfs/archive/ledger-" in out

    archives = _archives(git_repo)
    assert len(archives) == 1
    assert re.fullmatch(r"ledger-\d{8}T\d{6}Z-feat-old\.json", archives[0].name)
    archived = json.loads(archives[0].read_text(encoding="utf-8"))
    assert archived["status"] == "closed"
    assert [m["id"] for m in archived["milestones"]] == ["M1"]

    fresh = json.loads((git_repo / ".dfs" / "ledger.json").read_text(encoding="utf-8"))
    assert [m["id"] for m in fresh["milestones"]] == ["M2"]
    assert "status" not in fresh


def test_ledger_init_archives_completed_unclosed_ledger(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    _init_passed_ledger(git_repo, capsys, branch="feat/done")

    rc, out, err = run_cli_inproc(["-C", str(git_repo), "ledger", "init", "--milestones", "M9"], capsys)
    assert rc == 0, err
    assert "[ARCHIVED] .dfs/archive/ledger-" in out

    archived = json.loads(_archives(git_repo)[0].read_text(encoding="utf-8"))
    assert archived.get("status") != "closed"
    assert archived["milestones"] and all(m["passes"] for m in archived["milestones"])


def test_ledger_init_force_archives_active_ledger(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    assert run_cli_inproc(
        ["-C", str(git_repo), "ledger", "init", "--milestones", "M1", "--branch", "feat/busy"], capsys
    )[0] == 0

    rc, out, err = run_cli_inproc(
        ["-C", str(git_repo), "ledger", "init", "--milestones", "M2", "--force"], capsys
    )
    assert rc == 0, err
    assert "[ARCHIVED] .dfs/archive/ledger-" in out

    archives = _archives(git_repo)
    assert len(archives) == 1
    assert [m["id"] for m in json.loads(archives[0].read_text(encoding="utf-8"))["milestones"]] == ["M1"]
    fresh = json.loads((git_repo / ".dfs" / "ledger.json").read_text(encoding="utf-8"))
    assert [m["id"] for m in fresh["milestones"]] == ["M2"]
