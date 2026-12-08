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
    assert rc == 2
    assert "[BRANCH_MISMATCH] Ledger expects branch 'feat/isolated', current HEAD is 'main'." in err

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
    assert _read_ledger(git_repo)["milestones"][0]["rework_count"] == 1

    # Second failure -> exit 3 + exact unmistakable escalation banner on stdout
    rc2, out2, _ = run_cli_inproc(["-C", str(git_repo), "gate", "--milestone", "M1"], capsys)
    assert rc2 == 3
    assert _read_ledger(git_repo)["milestones"][0]["rework_count"] == 2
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
    assert rc == 2
    assert "SCOPE_VIOLATION" in err
    assert _read_ledger(git_repo)["milestones"][0]["rework_count"] == 0

    rc_am, _, _ = run_cli_inproc(
        ["-C", str(git_repo), "ledger", "amend-scope", "--milestone", "M1", "--add-files", "outside.py"],
        capsys,
    )
    assert rc_am == 0
    rc_ok, out_ok, _ = run_cli_inproc(["-C", str(git_repo), "gate", "--milestone", "M1"], capsys)
    assert rc_ok == 0
    assert "[GATE_PASS]" in out_ok


def test_gate_respects_gitignore_for_untracked_and_tracks_build_edits(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    (git_repo / ".gitignore").write_text("build/\n", encoding="utf-8", newline="\n")
    (git_repo / "build").mkdir()
    (git_repo / "build" / "release.sh").write_text("#!/bin/sh\necho ok\n", encoding="utf-8", newline="\n")
    assert git(git_repo, "add", "-f", ".gitignore", "build/release.sh").returncode == 0
    assert git(git_repo, "commit", "-m", "chore: add gitignore and tracked build script").returncode == 0
    assert git(git_repo, "checkout", "-b", "feat/gitignore-scope").returncode == 0

    pass_cmd = f'"{sys.executable}" -c "print(\'Ran 2 tests\\n\\nOK\')"'
    assert (
        run_cli_inproc(
            [
                "-C", str(git_repo), "ledger", "init",
                "--milestones", "M1",
                "--branch", "feat/gitignore-scope",
                "--files-allow", "allowed.py",
                "--test-cmd", pass_cmd,
            ],
            capsys,
        )[0]
        == 0
    )

    ignored_log = git_repo / "build" / "emulator-out" / "api37-release-smoke" / "log.txt"
    ignored_log.parent.mkdir(parents=True, exist_ok=True)
    ignored_log.write_text("smoke ok\n", encoding="utf-8", newline="\n")

    rc_ignored, out_ignored, err_ignored = run_cli_inproc(
        ["-C", str(git_repo), "gate", "--milestone", "M1"], capsys
    )
    assert rc_ignored == 0, err_ignored
    assert "[GATE_PASS]" in out_ignored
    assert _read_ledger(git_repo)["milestones"][0]["gate_receipt"]["dirty"] is False

    (git_repo / "build" / "release.sh").write_text("#!/bin/sh\necho changed\n", encoding="utf-8", newline="\n")
    rc_tracked, _, err_tracked = run_cli_inproc(
        ["-C", str(git_repo), "gate", "--milestone", "M1"], capsys
    )
    assert rc_tracked == 2
    assert "SCOPE_VIOLATION" in err_tracked
    assert git(git_repo, "checkout", "--", "build/release.sh").returncode == 0

    (git_repo / "outside.txt").write_text("unignored\n", encoding="utf-8", newline="\n")
    rc_unignored, _, err_unignored = run_cli_inproc(
        ["-C", str(git_repo), "gate", "--milestone", "M1"], capsys
    )
    assert rc_unignored == 2
    assert "SCOPE_VIOLATION" in err_unignored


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
                "files_allow": ["mod.py", "contract.json"],
                "test_cmd": f'"{sys.executable}" -c "print(\'3 passed\')"',
                "eval_required": True,
            }
        ],
    }
    (git_repo / "contract.json").write_text(json.dumps(spec), encoding="utf-8")
    assert git(git_repo, "add", "contract.json").returncode == 0
    assert git(git_repo, "commit", "-m", "chore: add contract").returncode == 0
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
        ["-C", str(git_repo), "ledger", "eval-pass", "--milestone", "M1", "--verdict", "PASS", "--commit", "HEAD"],
        capsys,
    )
    assert rc_ev_fail == 1

    # Gate pass -> eval-pass -> verify-stop exits 0
    assert run_cli_inproc(["-C", str(git_repo), "gate", "--milestone", "M1"], capsys)[0] == 0
    assert (
        run_cli_inproc(
            ["-C", str(git_repo), "ledger", "eval-pass", "--milestone", "M1", "--verdict", "PASS", "--commit", "HEAD"],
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
        ["-C", str(git_repo), "ledger", "eval-pass", "--milestone", "M1", "--verdict", "PASS", "--commit", "HEAD"],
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
    # Close on the ledger's own branch: cross-branch mutation is rejected by the binding guard.
    assert git(git_repo, "checkout", "-b", "feat/old").returncode == 0
    assert run_cli_inproc(
        ["-C", str(git_repo), "ledger", "init", "--milestones", "M1", "--branch", "feat/old"], capsys
    )[0] == 0
    assert run_cli_inproc(["-C", str(git_repo), "ledger", "close", "--force"], capsys)[0] == 0
    assert git(git_repo, "checkout", "main").returncode == 0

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


# ---------------------------------------------------------------------------
# Fix 1: stale .dfs/contract.json is archived on track S/M ledger init
# ---------------------------------------------------------------------------


def _write_dfs_contract(repo: pathlib.Path, spec: dict) -> pathlib.Path:
    contract = repo / ".dfs" / "contract.json"
    contract.parent.mkdir(parents=True, exist_ok=True)
    contract.write_text(json.dumps(spec), encoding="utf-8", newline="\n")
    return contract


def test_ledger_init_archives_stale_dfs_contract(git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]) -> None:
    contract = _write_dfs_contract(git_repo, {"milestones": [{"id": "OLD"}]})

    rc, out, err = run_cli_inproc(["-C", str(git_repo), "ledger", "init", "--milestones", "M1"], capsys)
    assert rc == 0, err
    assert "[ARCHIVED] .dfs/archive/contract-" in out
    # Stale contract removed from the active SSOT slot; ledger.json is the sole active truth.
    assert not contract.exists()
    assert (git_repo / ".dfs" / "ledger.json").is_file()

    archives = sorted((git_repo / ".dfs" / "archive").glob("contract-*.json"))
    assert len(archives) == 1
    assert re.fullmatch(r"contract-\d{8}T\d{6}Z-.+\.json", archives[0].name)
    assert json.loads(archives[0].read_text(encoding="utf-8"))["milestones"] == [{"id": "OLD"}]


def test_ledger_init_spec_json_dfs_contract_is_preserved(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    spec = {"branch": "main", "milestones": [{"id": "M1"}]}
    contract = _write_dfs_contract(git_repo, spec)

    rc, out, err = run_cli_inproc(
        ["-C", str(git_repo), "ledger", "init", "--spec-json", ".dfs/contract.json"], capsys
    )
    assert rc == 0, err
    # The exact file passed as --spec-json is the active contract, so it must NOT be archived.
    assert "[ARCHIVED] .dfs/archive/contract-" not in out
    assert contract.is_file()
    contract_archives = list((git_repo / ".dfs" / "archive").glob("contract-*.json"))
    assert contract_archives == []
    assert json.loads((git_repo / ".dfs" / "ledger.json").read_text(encoding="utf-8"))["spec_file"] == ".dfs/contract.json"


# ---------------------------------------------------------------------------
# Fix 3: gate byte-decoding fallback + narrow single Windows file-lock retry
# ---------------------------------------------------------------------------


def test_gate_decode_uses_locale_fallback_without_mojibake(monkeypatch: pytest.MonkeyPatch) -> None:
    from dfs_cli.ledger import gate as gate_mod

    # UTF-8 stays first choice.
    assert gate_mod._decode_subprocess_bytes("héllo".encode("utf-8")) == "héllo"
    assert gate_mod._decode_subprocess_bytes(b"") == ""
    assert gate_mod._decode_subprocess_bytes(None) == ""

    # Non-UTF-8 (GBK) Windows OS message must decode via the locale fallback, not mojibake.
    monkeypatch.setattr(gate_mod.locale, "getpreferredencoding", lambda do_setlocale=True: "cp936")
    gbk = "另一个程序正在使用此文件".encode("gbk")
    decoded = gate_mod._decode_subprocess_bytes(gbk)
    assert decoded == "另一个程序正在使用此文件"
    assert "\ufffd" not in decoded


def test_gate_retries_once_on_simulated_windows_file_lock(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str], monkeypatch: pytest.MonkeyPatch
) -> None:
    from dfs_cli.ledger import gate as gate_mod

    monkeypatch.setattr(gate_mod, "_lock_retry_enabled", lambda: True)
    monkeypatch.setattr(gate_mod, "_LOCK_RETRY_BACKOFF_S", 0.0)

    script = git_repo.parent / "gate_lock_sim.py"
    script.write_text(
        "import pathlib, sys\n"
        "c = pathlib.Path(sys.argv[1])\n"
        "n = int(c.read_text()) if c.exists() else 0\n"
        "c.write_text(str(n + 1))\n"
        "if n == 0:\n"
        "    sys.stderr.write('The file is being used by another process\\n')\n"
        "    sys.exit(1)\n"
        "sys.stdout.write('1 passed\\n')\n"
        "sys.exit(0)\n",
        encoding="utf-8",
        newline="\n",
    )
    counter = git_repo.parent / "lockcount.txt"
    test_cmd = f'"{sys.executable}" "{script}" "{counter}"'
    assert run_cli_inproc(
        ["-C", str(git_repo), "ledger", "init", "--milestones", "M1", "--test-cmd", test_cmd], capsys
    )[0] == 0
    assert run_cli_inproc(["-C", str(git_repo), "ledger", "start", "--milestone", "M1"], capsys)[0] == 0

    rc, out, err = run_cli_inproc(["-C", str(git_repo), "gate", "--milestone", "M1"], capsys)
    assert rc == 0, (out, err)
    assert "[GATE_RETRY] transient Windows file lock detected; retrying once (retried=true)" in err
    assert "[GATE_PASS]" in out
    # Exactly one retry -> the command ran twice.
    assert counter.read_text() == "2"
    # The transient lock attempt must NOT burn rework; gate still passed.
    data = json.loads((git_repo / ".dfs" / "ledger.json").read_text(encoding="utf-8"))
    assert data["milestones"][0]["rework_count"] == 0
    assert data["milestones"][0]["gate_receipt"]["passed"] is True


def test_gate_does_not_retry_ordinary_failure(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str], monkeypatch: pytest.MonkeyPatch
) -> None:
    from dfs_cli.ledger import gate as gate_mod

    monkeypatch.setattr(gate_mod, "_lock_retry_enabled", lambda: True)
    monkeypatch.setattr(gate_mod, "_LOCK_RETRY_BACKOFF_S", 0.0)

    script = git_repo.parent / "gate_fail_sim.py"
    script.write_text(
        "import pathlib, sys\n"
        "c = pathlib.Path(sys.argv[1])\n"
        "c.write_text(str(int(c.read_text()) + 1) if c.exists() else '1')\n"
        "print('1 failed, 0 passed')\n"
        "sys.exit(1)\n",
        encoding="utf-8",
        newline="\n",
    )
    counter = git_repo.parent / "failcount.txt"
    fail_cmd = f'"{sys.executable}" "{script}" "{counter}"'
    assert run_cli_inproc(
        ["-C", str(git_repo), "ledger", "init", "--milestones", "M1", "--test-cmd", fail_cmd], capsys
    )[0] == 0
    assert run_cli_inproc(["-C", str(git_repo), "ledger", "start", "--milestone", "M1"], capsys)[0] == 0

    rc, _, err = run_cli_inproc(["-C", str(git_repo), "gate", "--milestone", "M1"], capsys)
    assert rc == 1
    assert "[GATE_RETRY]" not in err
    # Ordinary failure runs exactly once (no retry).
    assert counter.read_text() == "1"


# ---------------------------------------------------------------------------
# Fix 1: amend-scope no-op guard + loud invalidation after a prior pass
# Fix 2: ledger close refuses incomplete ledgers (with --force escape hatch)
# ---------------------------------------------------------------------------


def _read_ledger(repo: pathlib.Path) -> dict:
    return json.loads((repo / ".dfs" / "ledger.json").read_text(encoding="utf-8"))


def _init_completed_m1(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str], branch: str, files_allow: str | None = None
) -> None:
    assert git(git_repo, "checkout", "-b", branch).returncode == 0
    pass_cmd = f'"{sys.executable}" -c "print(\'1 passed\')"'
    argv = ["-C", str(git_repo), "ledger", "init", "--milestones", "M1", "--branch", branch, "--test-cmd", pass_cmd]
    if files_allow:
        argv += ["--files-allow", files_allow]
    assert run_cli_inproc(argv, capsys)[0] == 0
    assert run_cli_inproc(["-C", str(git_repo), "ledger", "start", "--milestone", "M1"], capsys)[0] == 0
    assert run_cli_inproc(["-C", str(git_repo), "gate", "--milestone", "M1"], capsys)[0] == 0
    assert run_cli_inproc(
        ["-C", str(git_repo), "ledger", "eval-pass", "--milestone", "M1", "--verdict", "PASS", "--commit", "HEAD"], capsys
    )[0] == 0


def test_amend_scope_after_pass_resets_state_and_warns(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    _init_completed_m1(git_repo, capsys, branch="feat/amend")
    data = _read_ledger(git_repo)
    assert data["milestones"][0]["passes"] is True

    rc, out, err = run_cli_inproc(
        ["-C", str(git_repo), "ledger", "amend-scope", "--milestone", "M1", "--add-files", "newfile.py"],
        capsys,
    )
    assert rc == 0
    combined = out + err
    assert "[WARN]" in combined
    assert "scope changed after prior pass" in combined
    assert "reset to IN_PROGRESS (eval=-)" in combined
    assert "Re-run 'dfs-cli gate --milestone M1'" in combined

    m = _read_ledger(git_repo)["milestones"][0]
    assert m["status"] == "in_progress"
    assert m["passes"] is False
    assert m["eval_verdict"] is None
    assert "newfile.py" in m["files_allow"]


def test_amend_scope_noop_preserves_passed_state(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    _init_completed_m1(git_repo, capsys, branch="feat/noop", files_allow="existing.py")

    rc, out, err = run_cli_inproc(
        ["-C", str(git_repo), "ledger", "amend-scope", "--milestone", "M1", "--add-files", "existing.py"],
        capsys,
    )
    assert rc == 0
    combined = out + err
    assert "[NOOP]" in combined
    assert "status unchanged" in combined

    m = _read_ledger(git_repo)["milestones"][0]
    assert m["status"] == "completed"
    assert m["passes"] is True
    assert m["eval_verdict"] == "PASS"
    assert m["files_allow"] == ["existing.py"]


def test_close_blocks_incomplete_ledger(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    assert git(git_repo, "checkout", "-b", "feat/incomplete").returncode == 0
    assert run_cli_inproc(
        ["-C", str(git_repo), "ledger", "init", "--milestones", "M1", "--branch", "feat/incomplete"], capsys
    )[0] == 0
    assert run_cli_inproc(["-C", str(git_repo), "ledger", "start", "--milestone", "M1"], capsys)[0] == 0

    rc, _, err = run_cli_inproc(["-C", str(git_repo), "ledger", "close"], capsys)
    assert rc == 1
    assert "[BLOCKED]" in err
    assert "0/1 milestones passed" in err
    assert "M1: status=IN_PROGRESS" in err
    assert "--force" in err

    # Ledger must remain unmutated/unclosed.
    data = _read_ledger(git_repo)
    assert data.get("status") != "closed"
    assert "closed_at" not in data
    assert data["milestones"][0]["status"] == "in_progress"


def test_eval_pass_then_amend_then_close_is_blocked(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    _init_completed_m1(git_repo, capsys, branch="feat/combo")

    # A post-pass scope amendment invalidates completion, so M1 is no longer passed.
    rc_am, out_am, err_am = run_cli_inproc(
        ["-C", str(git_repo), "ledger", "amend-scope", "--milestone", "M1", "--add-files", "extra.py"],
        capsys,
    )
    assert rc_am == 0
    assert "[WARN]" in (out_am + err_am)

    # close must now refuse the incomplete ledger until re-gated/re-evaluated.
    rc, _, err = run_cli_inproc(["-C", str(git_repo), "ledger", "close"], capsys)
    assert rc == 1
    assert "[BLOCKED]" in err
    assert "0/1 milestones passed" in err


def test_close_force_records_reason_on_incomplete_ledger(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    assert git(git_repo, "checkout", "-b", "feat/force").returncode == 0
    assert run_cli_inproc(
        ["-C", str(git_repo), "ledger", "init", "--milestones", "M1", "--branch", "feat/force"], capsys
    )[0] == 0

    rc, out, err = run_cli_inproc(
        ["-C", str(git_repo), "ledger", "close", "--force", "--reason", "abandoned"], capsys
    )
    assert rc == 0
    combined = out + err
    assert "[WARN]" in combined
    assert "Force-closed incomplete ledger (0/1 passed)" in combined

    data = _read_ledger(git_repo)
    assert data["status"] == "closed"
    assert data["forced"] is True
    assert data["close_reason"] == "abandoned"


def test_close_fully_passed_ledger_ok(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    _init_completed_m1(git_repo, capsys, branch="feat/complete")

    rc, out, err = run_cli_inproc(["-C", str(git_repo), "ledger", "close"], capsys)
    assert rc == 0, err
    assert "[OK]" in out
    assert "status=closed" in out

    data = _read_ledger(git_repo)
    assert data["status"] == "closed"
    assert "forced" not in data


def test_status_shows_closed_and_off_branch_hint(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    _init_completed_m1(git_repo, capsys, branch="feat/closed-status")
    rc, _, err = run_cli_inproc(["-C", str(git_repo), "ledger", "close"], capsys)
    assert rc == 0, err

    # Closed ledger on same branch displays status=closed without off-branch hint.
    rc_same, out_same, err_same = run_cli_inproc(["-C", str(git_repo), "ledger", "status"], capsys)
    assert rc_same == 0, err_same
    assert "status=closed" in out_same
    assert "branch=feat/closed-status" in out_same
    assert "off-branch" not in out_same

    # Switching to main keeps status=closed and appends off-branch hint.
    assert git(git_repo, "checkout", "main").returncode == 0
    rc_main, out_main, err_main = run_cli_inproc(["-C", str(git_repo), "ledger", "status"], capsys)
    assert rc_main == 0, err_main
    assert "status=closed" in out_main
    assert "off-branch; current=main" in out_main


def _init_union_repo(git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str], branch: str) -> None:
    assert git(git_repo, "checkout", "-b", branch).returncode == 0
    spec = {
        "branch": branch,
        "test_cmd": f'"{sys.executable}" -c "print(\'2 passed\')"',
        "milestones": [
            {"id": "M1", "files_allow": ["a.py"]},
            {"id": "M2", "files_allow": ["b.py"]},
        ],
    }
    (git_repo / ".dfs").mkdir(parents=True, exist_ok=True)
    (git_repo / ".dfs" / "spec.json").write_text(json.dumps(spec), encoding="utf-8")
    assert run_cli_inproc(["-C", str(git_repo), "ledger", "init", "--spec-json", ".dfs/spec.json"], capsys)[0] == 0


def test_gate_all_eval_pass_all_and_close(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    _init_union_repo(git_repo, capsys, branch="feat/union")

    # Cross-milestone commit touching both a.py and b.py
    (git_repo / "a.py").write_text("a = 1\n", encoding="utf-8")
    (git_repo / "b.py").write_text("b = 1\n", encoding="utf-8")
    assert git(git_repo, "add", "a.py", "b.py").returncode == 0
    assert git(git_repo, "commit", "-m", "feat: cross-milestone remediation").returncode == 0

    rc_gate, out_gate, err_gate = run_cli_inproc(["-C", str(git_repo), "gate", "--all"], capsys)
    assert rc_gate == 0, err_gate
    assert "[GATE_PASS] 'all'" in out_gate

    bg = _read_ledger(git_repo)["branch_gate"]
    assert bg["passed"] is True
    assert bg["dirty"] is False
    assert bg["tree_hash"] == git(git_repo, "rev-parse", "HEAD^{tree}").stdout.strip()
    assert bg["head_sha"] == git(git_repo, "rev-parse", "HEAD").stdout.strip()

    rc_ev, out_ev, err_ev = run_cli_inproc(
        ["-C", str(git_repo), "ledger", "eval-pass", "--all", "--verdict", "PASS", "--commit", "HEAD"], capsys
    )
    assert rc_ev == 0, err_ev
    assert "[PASS] All 2 milestone(s)" in out_ev

    rc_cl, out_cl, err_cl = run_cli_inproc(["-C", str(git_repo), "ledger", "close"], capsys)
    assert rc_cl == 0, err_cl
    assert "[OK] Closed ledger" in out_cl


def test_gate_all_and_eval_pass_all_fail_closed_guards(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    _init_union_repo(git_repo, capsys, branch="feat/union-guards")

    # eval-pass --all blocked before gate --all
    rc_no_gate, _, err_no_gate = run_cli_inproc(
        ["-C", str(git_repo), "ledger", "eval-pass", "--all", "--verdict", "PASS", "--commit", "HEAD"], capsys
    )
    assert rc_no_gate == 1
    assert "[BLOCKED]" in err_no_gate

    # Dirty tree blocks gate --all
    (git_repo / "a.py").write_text("a = 1\n", encoding="utf-8")
    rc_dirty, _, err_dirty = run_cli_inproc(["-C", str(git_repo), "gate", "--all"], capsys)
    assert rc_dirty == 2
    assert "[BLOCKED] Working tree is dirty" in err_dirty

    # Tree-hash mismatch blocks eval-pass --all
    assert git(git_repo, "add", "a.py").returncode == 0
    assert git(git_repo, "commit", "-m", "feat: a1").returncode == 0
    assert run_cli_inproc(["-C", str(git_repo), "gate", "--all"], capsys)[0] == 0
    (git_repo / "a.py").write_text("a = 2\n", encoding="utf-8")
    assert git(git_repo, "add", "a.py").returncode == 0
    assert git(git_repo, "commit", "-m", "feat: drift after gate").returncode == 0
    rc_mismatch, _, err_mismatch = run_cli_inproc(
        ["-C", str(git_repo), "ledger", "eval-pass", "--all", "--verdict", "PASS", "--commit", "HEAD"], capsys
    )
    assert rc_mismatch == 1
    assert "[BLOCKED]" in err_mismatch

    # Out-of-union-scope commit fails gate --all with SCOPE_VIOLATION
    (git_repo / "rogue.py").write_text("x = 1\n", encoding="utf-8")
    assert git(git_repo, "add", "rogue.py").returncode == 0
    assert git(git_repo, "commit", "-m", "chore: rogue file").returncode == 0
    rc_scope, _, err_scope = run_cli_inproc(["-C", str(git_repo), "gate", "--all"], capsys)
    assert rc_scope == 2
    assert "[SCOPE_VIOLATION]" in err_scope


def test_start_dirty_guard_immutable_base_and_reset_base_audit(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    assert git(git_repo, "checkout", "-b", "feat/start-guard").returncode == 0
    pass_cmd = f'"{sys.executable}" -c "print(\'1 passed\')"'
    assert run_cli_inproc(
        ["-C", str(git_repo), "ledger", "init", "--milestones", "M1,M2", "--branch", "feat/start-guard", "--test-cmd", pass_cmd],
        capsys,
    )[0] == 0

    sha0 = git(git_repo, "rev-parse", "HEAD").stdout.strip()
    assert run_cli_inproc(["-C", str(git_repo), "ledger", "start", "--milestone", "M1"], capsys)[0] == 0
    assert _read_ledger(git_repo)["milestones"][0]["base_sha"] == sha0

    # Dirty tree blocks starting M2
    (git_repo / "work.py").write_text("x = 1\n", encoding="utf-8")
    rc_dirty, _, err_dirty = run_cli_inproc(["-C", str(git_repo), "ledger", "start", "--milestone", "M2"], capsys)
    assert rc_dirty == 2
    assert "[BLOCKED] Dirty working tree" in err_dirty

    # Commit and re-start M1: base_sha must stay immutable at sha0
    assert git(git_repo, "add", "work.py").returncode == 0
    assert git(git_repo, "commit", "-m", "feat: m1 work").returncode == 0
    sha1 = git(git_repo, "rev-parse", "HEAD").stdout.strip()
    assert sha1 != sha0

    assert run_cli_inproc(["-C", str(git_repo), "gate", "--milestone", "M1"], capsys)[0] == 0
    assert run_cli_inproc(["-C", str(git_repo), "ledger", "start", "--milestone", "M1"], capsys)[0] == 0
    assert _read_ledger(git_repo)["milestones"][0]["base_sha"] == sha0

    # --reset-base requires non-empty --reason
    rc_no_reason, _, err_no_reason = run_cli_inproc(
        ["-C", str(git_repo), "ledger", "start", "--milestone", "M1", "--reset-base"], capsys
    )
    assert rc_no_reason == 2
    assert "--reason" in err_no_reason

    # --reset-base --reason updates base_sha, invalidates receipts, and appends audit entry
    assert run_cli_inproc(["-C", str(git_repo), "gate", "--milestone", "M1"], capsys)[0] == 0
    rc_reset, _, err_reset = run_cli_inproc(
        ["-C", str(git_repo), "ledger", "start", "--milestone", "M1", "--reset-base", "--reason", "rebase hotfix"],
        capsys,
    )
    assert rc_reset == 0, err_reset
    ledger = _read_ledger(git_repo)
    m1 = ledger["milestones"][0]
    assert m1["base_sha"] == sha1
    assert m1["gate_receipt"] is None
    assert m1["eval_verdict"] is None
    assert len(ledger["base_resets"]) == 1
    entry = ledger["base_resets"][0]
    assert entry["milestone"] == "M1"
    assert entry["old_base"] == sha0
    assert entry["new_base"] == sha1
    assert entry["reason"] == "rebase hotfix"
    assert entry["ts"]


def test_gate_failure_writes_log_and_bounded_high_snr_tail(
    git_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    assert git(git_repo, "checkout", "-b", "feat/log-tail").returncode == 0
    script = git_repo.parent / "log_tail_fail.py"
    script.write_text(
        "import sys\n"
        "for i in range(120):\n"
        "    print(f'noise line {i:03d} ' + 'x' * 30)\n"
        "print('FAILED tests/test_demo.py::test_calc')\n"
        "print('AssertionError: expected 42 got 0')\n"
        "for j in range(10):\n"
        "    print(f'summary {j}')\n"
        "sys.exit(1)\n",
        encoding="utf-8",
        newline="\n",
    )
    fail_cmd = f'"{sys.executable}" "{script}"'
    assert run_cli_inproc(
        ["-C", str(git_repo), "ledger", "init", "--milestones", "M1", "--branch", "feat/log-tail", "--test-cmd", fail_cmd],
        capsys,
    )[0] == 0

    rc, _, err = run_cli_inproc(["-C", str(git_repo), "gate", "--milestone", "M1"], capsys)
    assert rc == 1
    log_path = git_repo / ".dfs" / "logs" / "last-gate-M1.log"
    assert log_path.is_file()
    raw_log = log_path.read_text(encoding="utf-8")
    assert "noise line 000" in raw_log
    assert "AssertionError: expected 42 got 0" in raw_log

    assert "FAILED tests/test_demo.py::test_calc" in err
    assert "AssertionError: expected 42 got 0" in err
    assert "Full log: .dfs/logs/last-gate-M1.log" in err
    excerpt_part = err.split("Full log: .dfs/logs/last-gate-M1.log")[0].strip()
    assert len(excerpt_part) <= 2500
