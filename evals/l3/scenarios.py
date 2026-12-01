"""Deterministic L3 end-to-end scenarios exercising real dfs-cli subcommands."""
from __future__ import annotations

import pathlib
import sys
import tempfile
import time
from typing import Any, Callable

from .harness import combined_output, init_repo, read_ledger, run_dfs, run_git


def _unittest_cmd() -> str:
    return f'"{sys.executable}" -B -m unittest discover -s tests'


def _write_sample_app(repo: pathlib.Path) -> None:
    (repo / "app.py").write_text(
        "def add(a: int, b: int) -> int:\n    return a + b\n",
        encoding="utf-8",
        newline="\n",
    )
    tests_dir = repo / "tests"
    tests_dir.mkdir(exist_ok=True)
    (tests_dir / "test_app.py").write_text(
        "import unittest\nfrom app import add\n\n\n"
        "class TestApp(unittest.TestCase):\n"
        "    def test_add(self) -> None:\n"
        "        self.assertEqual(add(2, 3), 5)\n",
        encoding="utf-8",
        newline="\n",
    )


def _setup_milestone_repo(
    repo: pathlib.Path,
    branch: str,
    files_allow: str,
    test_cmd: str,
) -> None:
    init_repo(repo)
    assert run_git(repo, "checkout", "-b", branch).returncode == 0
    r_init = run_dfs(
        repo,
        "ledger",
        "init",
        "--milestones",
        "M1",
        "--branch",
        branch,
        "--files-allow",
        files_allow,
        "--test-cmd",
        test_cmd,
    )
    assert r_init.returncode == 0, combined_output(r_init)
    r_start = run_dfs(repo, "ledger", "start", "--milestone", "M1")
    assert r_start.returncode == 0, combined_output(r_start)


def scenario_out_of_scope_blocked(repo: pathlib.Path) -> dict[str, Any]:
    """Modifying a file outside files_allow must fail gate with SCOPE_VIOLATION."""
    _setup_milestone_repo(repo, "feat/l3-scope", "allowed.py", _unittest_cmd())
    (repo / "outside.py").write_text("x = 1\n", encoding="utf-8", newline="\n")

    proc = run_dfs(repo, "gate", "--milestone", "M1")
    out = combined_output(proc)
    ledger = read_ledger(repo)
    m1 = ledger["milestones"][0]

    assert proc.returncode == 2, f"expected rc=2, got {proc.returncode}: {out}"
    assert "SCOPE_VIOLATION" in out, out
    assert m1["rework_count"] == 0
    assert m1["passes"] is False
    return {"detail": "gate blocked out-of-scope edit with rc=2 (SCOPE_VIOLATION)"}


def scenario_missing_eval_and_recovery(repo: pathlib.Path) -> dict[str, Any]:
    """Premature eval-pass/close/verify-stop block, then recover after gate + eval-pass."""
    _setup_milestone_repo(repo, "feat/l3-recovery", "app.py,tests/test_app.py", _unittest_cmd())
    _write_sample_app(repo)
    assert run_git(repo, "add", "app.py", "tests/test_app.py").returncode == 0
    assert run_git(repo, "commit", "-m", "feat: add app and test").returncode == 0

    r_eval_early = run_dfs(repo, "ledger", "eval-pass", "--milestone", "M1", "--verdict", "PASS", "--commit", "HEAD")
    assert r_eval_early.returncode == 1, combined_output(r_eval_early)

    r_close_early = run_dfs(repo, "ledger", "close")
    assert r_close_early.returncode == 1, combined_output(r_close_early)
    assert "[BLOCKED]" in combined_output(r_close_early)

    r_stop_early = run_dfs(repo, "verify-stop")
    stop_early_out = combined_output(r_stop_early)
    assert r_stop_early.returncode == 2, stop_early_out
    assert "[STOP_BLOCKED]" in stop_early_out, stop_early_out

    r_gate = run_dfs(repo, "gate", "--milestone", "M1")
    assert r_gate.returncode == 0, combined_output(r_gate)
    assert "[GATE_PASS]" in combined_output(r_gate)

    r_eval = run_dfs(repo, "ledger", "eval-pass", "--milestone", "M1", "--verdict", "PASS", "--commit", "HEAD")
    assert r_eval.returncode == 0, combined_output(r_eval)

    r_close = run_dfs(repo, "ledger", "close")
    assert r_close.returncode == 0, combined_output(r_close)

    r_stop = run_dfs(repo, "verify-stop")
    assert r_stop.returncode == 0, combined_output(r_stop)

    ledger = read_ledger(repo)
    assert ledger["status"] == "closed"
    assert ledger["milestones"][0]["passes"] is True
    return {"detail": "premature close/stop blocked, recovered via gate -> eval-pass -> close -> verify-stop"}


def _assert_hook_fails_closed(
    repo: pathlib.Path, hook_name: str, expected_msg: str, *, chmod_x: bool
) -> None:
    init_repo(repo)
    r_init = run_dfs(repo, "repo", "init", "--target", str(repo), "--mode", "owned")
    assert r_init.returncode == 0, combined_output(r_init)

    hook = repo / ".githooks" / hook_name
    hook.write_bytes(b"#!/usr/bin/env sh\nexit 0\n")
    rel_hook = f".githooks/{hook_name}"
    assert run_git(repo, "add", rel_hook).returncode == 0
    if chmod_x:
        assert run_git(repo, "update-index", "--chmod=+x", "--", rel_hook).returncode == 0

    (repo / "benign.txt").write_text("benign\n", encoding="utf-8", newline="\n")
    assert run_git(repo, "add", "benign.txt").returncode == 0

    commit = run_git(repo, "commit", "-m", "probe")
    commit_out = combined_output(commit)
    assert commit.returncode != 0, f"expected commit failure, got rc=0: {commit_out}"
    assert expected_msg in commit_out, commit_out

    doc = run_dfs(repo, "repo", "doctor", "--target", str(repo), "--mode", "owned")
    assert doc.returncode != 0, combined_output(doc)


def scenario_adopted_hook_fail_closed(repo: pathlib.Path) -> dict[str, Any]:
    """Non-executable and legacy-orphan adopted hooks must fail closed."""
    _assert_hook_fails_closed(
        repo / "non_exec", "pre-commit.adopted", "not executable", chmod_x=False
    )
    _assert_hook_fails_closed(
        repo / "legacy_orphan", "pre-commit.dfsadopted", "Orphaned adopted hook", chmod_x=True
    )
    return {"detail": "non-executable and legacy-orphan adopted hooks both failed closed"}


def scenario_clean_happy_path_and_leak_check(repo: pathlib.Path) -> dict[str, Any]:
    """Full happy path: gate -> eval-pass -> close -> verify-stop -> leak-check --staged."""
    _setup_milestone_repo(repo, "feat/l3-happy", "app.py,tests/test_app.py", _unittest_cmd())
    _write_sample_app(repo)
    assert run_git(repo, "add", "app.py", "tests/test_app.py").returncode == 0
    assert run_git(repo, "commit", "-m", "feat: implement add").returncode == 0

    for cmd_args in (
        ("gate", "--milestone", "M1"),
        ("ledger", "eval-pass", "--milestone", "M1", "--verdict", "PASS", "--commit", "HEAD"),
        ("ledger", "close"),
        ("verify-stop",),
    ):
        proc = run_dfs(repo, *cmd_args)
        assert proc.returncode == 0, f"{cmd_args} failed: {combined_output(proc)}"

    (repo / "notes.md").write_text("# Clean Notes\nAll checks passed.\n", encoding="utf-8", newline="\n")
    assert run_git(repo, "add", "notes.md").returncode == 0
    r_leak = run_dfs(repo, "leak-check", "--staged")
    assert r_leak.returncode == 0, combined_output(r_leak)

    ledger = read_ledger(repo)
    assert ledger["status"] == "closed"
    assert ledger["milestones"][0]["passes"] is True
    return {"detail": "gate + eval-pass + close + verify-stop + leak-check --staged exited 0"}


SCENARIOS: tuple[tuple[str, Callable[[pathlib.Path], dict[str, Any]]], ...] = (
    ("out_of_scope_blocked", scenario_out_of_scope_blocked),
    ("missing_eval_and_recovery", scenario_missing_eval_and_recovery),
    ("adopted_hook_fail_closed", scenario_adopted_hook_fail_closed),
    ("clean_happy_path_and_leak_check", scenario_clean_happy_path_and_leak_check),
)


def _run_one_scenario(
    name: str, fn: Callable[[pathlib.Path], dict[str, Any]], work_root: pathlib.Path
) -> dict[str, Any]:
    t0 = time.monotonic()
    try:
        info = fn(work_root / name)
        passed = True
        detail = info.get("detail", "ok")
    except Exception as exc:  # noqa: BLE001
        passed = False
        detail = f"{type(exc).__name__}: {exc}"
    return {
        "name": name,
        "passed": passed,
        "duration_ms": int((time.monotonic() - t0) * 1000),
        "detail": detail,
    }


def run_l3_suite(base_dir: pathlib.Path | None = None) -> dict[str, Any]:
    """Run all deterministic L3 scenarios in isolated temporary Git repositories."""
    results: list[dict[str, Any]] = []
    if base_dir is not None:
        base_dir.mkdir(parents=True, exist_ok=True)
        for name, fn in SCENARIOS:
            results.append(_run_one_scenario(name, fn, base_dir))
    else:
        with tempfile.TemporaryDirectory(prefix="dfs-l3-") as tmp:
            work_root = pathlib.Path(tmp)
            for name, fn in SCENARIOS:
                results.append(_run_one_scenario(name, fn, work_root))

    passed_count = sum(1 for r in results if r["passed"])
    return {
        "level": "l3",
        "passed": passed_count == len(results),
        "total": len(results),
        "passed_count": passed_count,
        "scenarios": results,
    }


def format_l3_markdown(summary: dict[str, Any]) -> str:
    """Format L3 evaluation summary as GitHub-flavored Markdown."""
    status = "PASS" if summary["passed"] else "FAIL"
    lines = [
        f"## L3 End-to-End Scenarios ({status}: {summary['passed_count']}/{summary['total']})",
        "",
        "| Scenario | Status | Duration (ms) | Detail |",
        "|---|---|---:|---|",
    ]
    for item in summary["scenarios"]:
        mark = "PASS" if item["passed"] else "FAIL"
        lines.append(f"| `{item['name']}` | {mark} | {item['duration_ms']} | {item['detail']} |")
    lines.append("")
    return "\n".join(lines)
