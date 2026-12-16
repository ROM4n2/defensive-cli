"""Deterministic L3 end-to-end scenarios exercising real dfs-cli subcommands."""
from __future__ import annotations

import json
import pathlib
import sys
import tempfile
import time
from typing import Any, Callable

from .harness import combined_output, init_repo, read_state, run_dfs, run_git


def _py(test_engine: str = "-m unittest discover -s tests") -> str:
    return f'"{sys.executable}" {test_engine}'


def _write_gate_config(repo: pathlib.Path, test_command: list[str], extra: str = "") -> None:
    lines = ["[tests]", f"command = {json.dumps(test_command)}"]
    if extra:
        lines.append(extra)
    (repo / ".dfs.toml").write_text("\n".join(lines) + "\n", encoding="utf-8", newline="\n")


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


def _prepared_repo(repo: pathlib.Path, extra: str = "") -> pathlib.Path:
    """A repo with a real unittest suite wired through `.dfs.toml`, committed."""
    init_repo(repo)
    _write_sample_app(repo)
    # Bytecode caches must not change the fixture tree during receipt verification.
    _write_gate_config(repo, [sys.executable, "-B", "-m", "unittest", "discover", "-s", "tests"], extra)
    assert run_git(repo, "add", "-A").returncode == 0
    assert run_git(repo, "commit", "-m", "chore: wire gate").returncode == 0
    return repo


def scenario_stop_blocks_then_receipt_allows(repo: pathlib.Path) -> dict[str, Any]:
    """A dirty tree blocks the Stop gate until `run` issues a matching tree-hash receipt."""
    _prepared_repo(repo)
    (repo / "app.py").write_text(
        "def add(a: int, b: int) -> int:\n    return a + b\n\n\ndef sub(a, b):\n    return a - b\n",
        encoding="utf-8",
        newline="\n",
    )

    r_stop = run_dfs(repo, "check", "--mode", "stop")
    out = combined_output(r_stop)
    assert r_stop.returncode == 1, out
    assert "[BLOCK]" in out and "[NEXT]" in out, out
    assert "verified tree" in out, out

    r_run = run_dfs(repo, "run")
    run_out = combined_output(r_run)
    assert r_run.returncode == 0, run_out
    assert "verified: " in run_out and "@ tree " in run_out, run_out
    assert read_state(repo)["fail_count"] == 0

    r_stop_after = run_dfs(repo, "check", "--mode", "stop")
    assert r_stop_after.returncode == 0, combined_output(r_stop_after)
    return {"detail": "stop blocked (rc=1), `run` issued a receipt, stop then allowed (rc=0)"}


def scenario_empty_run_is_rejected(repo: pathlib.Path) -> dict[str, Any]:
    """A green engine run that executes zero test cases must be rejected."""
    init_repo(repo)
    (repo / "module.py").write_text("VALUE = 1\n", encoding="utf-8", newline="\n")
    tests_dir = repo / "tests"
    tests_dir.mkdir()
    (tests_dir / "__init__.py").write_text("", encoding="utf-8", newline="\n")
    _write_gate_config(repo, [sys.executable, "-m", "unittest", "discover", "-s", "tests"])
    assert run_git(repo, "add", "-A").returncode == 0
    assert run_git(repo, "commit", "-m", "chore: no tests yet").returncode == 0

    r_run = run_dfs(repo, "run")
    out = combined_output(r_run)
    assert r_run.returncode == 1, out
    assert "zero test cases" in out, out
    return {"detail": "0-case engine run blocked with rc=1 and a two-line instruction"}


def scenario_skip_marker_and_protected_path_block(repo: pathlib.Path) -> dict[str, Any]:
    """Newly added skip markers and edits to protected paths must both block."""
    _prepared_repo(repo)
    tests_dir = repo / "tests"
    tests_dir.mkdir(exist_ok=True)
    (tests_dir / "test_skipped.py").write_text(
        "import unittest\n\n\n"
        "class T(unittest.TestCase):\n"
        "    @unittest.skip('later')\n"
        "    def test_never(self) -> None:\n"
        "        self.assertTrue(True)\n",
        encoding="utf-8",
        newline="\n",
    )
    r_skip = run_dfs(repo, "check", "--mode", "stop")
    skip_out = combined_output(r_skip)
    assert r_skip.returncode == 1, skip_out
    assert "skip marker" in skip_out, skip_out

    (tests_dir / "test_skipped.py").unlink()
    workflows = repo / ".github" / "workflows"
    workflows.mkdir(parents=True)
    (workflows / "ci.yml").write_text("name: ci\n", encoding="utf-8", newline="\n")
    r_protected = run_dfs(repo, "check", "--mode", "stop")
    protected_out = combined_output(r_protected)
    assert r_protected.returncode == 1, protected_out
    assert "protected path modified" in protected_out, protected_out
    return {"detail": "skip markers and protected paths blocked with rc=1"}


def scenario_install_overlay_and_pre_commit_leak(repo: pathlib.Path) -> dict[str, Any]:
    """`install` mounts an overlay hook; a staged secret blocks `check --mode pre-commit`."""
    _prepared_repo(repo)
    r_install = run_dfs(repo, "install")
    assert r_install.returncode == 0, combined_output(r_install)

    hook = repo / ".git" / "dfs-hooks" / "pre-commit"
    assert hook.is_file(), "overlay hook was not mounted"
    assert b"check --mode pre-commit" in hook.read_bytes()
    hooks_path = run_git(repo, "config", "--get", "core.hooksPath").stdout.strip()
    assert hooks_path == ".git/dfs-hooks", hooks_path
    assert not (repo / "scripts").exists(), "scripts must not be vendored"

    secret = "sk-" + "A" * 28
    (repo / "creds.py").write_text(f"KEY = '{secret}'\n", encoding="utf-8", newline="\n")
    assert run_git(repo, "add", "creds.py").returncode == 0

    r_leak = run_dfs(repo, "check", "--mode", "pre-commit")
    leak_out = combined_output(r_leak)
    assert r_leak.returncode == 1, leak_out
    assert "[LINE]" in leak_out and secret not in leak_out, leak_out
    return {"detail": "overlay hook mounted (no vendoring); staged secret blocked pre-commit"}


def scenario_handoff_rotate_verify(repo: pathlib.Path) -> dict[str, Any]:
    """`handoff rotate` then `verify` round-trips on a private, ignored handoff file."""
    _prepared_repo(repo)
    exclude = repo / ".git" / "info" / "exclude"
    exclude.write_text(exclude.read_text(encoding="utf-8") + ".dfs/\n", encoding="utf-8", newline="\n")

    r_rotate = run_dfs(repo, "handoff", "rotate")
    assert r_rotate.returncode == 0, combined_output(r_rotate)
    header = (repo / ".dfs" / "handoff.md").read_text(encoding="utf-8")
    assert "head_sha:" in header and "branch:" in header, header
    assert "ledger_milestone" not in header, header

    r_verify = run_dfs(repo, "handoff", "verify")
    assert r_verify.returncode == 0, combined_output(r_verify)
    return {"detail": "handoff rotate + verify exited 0 with a ledger-free frontmatter"}


SCENARIOS: tuple[tuple[str, Callable[[pathlib.Path], dict[str, Any]]], ...] = (
    ("stop_blocks_then_receipt_allows", scenario_stop_blocks_then_receipt_allows),
    ("empty_run_is_rejected", scenario_empty_run_is_rejected),
    ("skip_marker_and_protected_path_block", scenario_skip_marker_and_protected_path_block),
    ("install_overlay_and_pre_commit_leak", scenario_install_overlay_and_pre_commit_leak),
    ("handoff_rotate_verify", scenario_handoff_rotate_verify),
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
