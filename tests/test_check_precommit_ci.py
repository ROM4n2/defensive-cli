"""`dfs-cli check --mode pre-commit|ci`: the staged and full-audit layers."""
from __future__ import annotations

import json
import pathlib

import pytest

from conftest import git, init_git_repo, python_snippet, run_cli_inproc, write_dfs_toml

SECRET = "sk-" + "A" * 28
HOST_PATH = "D:/" + "Code/legacy/file.py"


def _check(repo: pathlib.Path, capsys: pytest.CaptureFixture[str], *args: str) -> tuple[int, str, str]:
    return run_cli_inproc(["-C", str(repo), "check", *args], capsys)


def _commit(repo: pathlib.Path, message: str) -> None:
    git(repo, "add", "-A")
    assert git(repo, "commit", "-m", message).returncode == 0


# ---------------------------------------------------------------------------
# pre-commit
# ---------------------------------------------------------------------------


def test_pre_commit_passes_on_a_clean_stage(gate_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]) -> None:
    rc, out, err = _check(gate_repo, capsys, "--mode", "pre-commit")
    assert rc == 0, err
    assert "[PASS] pre-commit" in out


def test_pre_commit_blocks_staged_secret(gate_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]) -> None:
    (gate_repo / "app.py").write_text(f"TOKEN = '{SECRET}'\n", encoding="utf-8", newline="\n")
    git(gate_repo, "add", "app.py")
    rc, _, err = _check(gate_repo, capsys, "--mode", "pre-commit")
    assert rc == 1
    assert "[LINE]" in err
    assert "[BLOCK] pre-commit gate failed" in err
    assert "[NEXT]" in err


def test_pre_commit_blocks_tracked_dot_dfs(gate_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]) -> None:
    (gate_repo / ".dfs").mkdir()
    (gate_repo / ".dfs" / "handoff.md").write_text("x\n", encoding="utf-8", newline="\n")
    git(gate_repo, "add", "-f", ".dfs/handoff.md")
    rc, _, err = _check(gate_repo, capsys, "--mode", "pre-commit")
    assert rc == 1
    assert "isolation" in err
    assert "tracked by git" in err


def test_pre_commit_blocks_staged_conflict_markers(
    gate_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    (gate_repo / "conflict.txt").write_text(
        "<" * 7 + " HEAD\nours\n" + "=" * 7 + "\ntheirs\n" + ">" * 7 + " branch\n",
        encoding="utf-8",
        newline="\n",
    )
    git(gate_repo, "add", "conflict.txt")
    rc, _, err = _check(gate_repo, capsys, "--mode", "pre-commit")
    assert rc == 1
    assert "[CONFLICT]" in err


# ---------------------------------------------------------------------------
# ci
# ---------------------------------------------------------------------------


def test_ci_structure_detects_cycle_stub_and_vacuous_test(
    tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = init_git_repo(tmp_path / "struct")
    pkg = repo / "pkg"
    pkg.mkdir()
    (pkg / "__init__.py").write_text("", encoding="utf-8", newline="\n")
    (pkg / "a.py").write_text("import pkg.b\n\n\ndef f():\n    pass\n", encoding="utf-8", newline="\n")
    (pkg / "b.py").write_text("import pkg.a\n", encoding="utf-8", newline="\n")
    (pkg / "test_sample.py").write_text("def test_nothing():\n    pass\n", encoding="utf-8", newline="\n")
    _commit(repo, "feat: seed debt")

    rc, _, err = _check(repo, capsys, "--mode", "ci", "--only", "structure")
    assert rc == 1
    assert "[CYCLE]" in err
    assert "[STUB]" in err
    assert "[VACUOUS_TEST]" in err
    assert "[BLOCK] ci gate failed: structure" in err


def test_ci_structure_skips_without_python_modules(
    tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = init_git_repo(tmp_path / "no_py")
    rc, out, err = _check(repo, capsys, "--mode", "ci", "--only", "structure")
    assert rc == 0, err
    assert "[SKIP] structure: no Python modules found" in out


def test_ci_map_status_is_skipped_when_no_map_exists(
    gate_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    rc, out, err = _check(gate_repo, capsys, "--mode", "ci", "--only", "map-status")
    assert rc == 0, err
    assert "[SKIP] step: map-status" in out


def test_ci_map_status_blocks_stale_map(tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]) -> None:
    repo = init_git_repo(tmp_path / "map")
    write_dfs_toml(repo, command=python_snippet("print('1 passed')"), extra="[gate]\nmap_max_stale_commits = 1")
    _commit(repo, "chore: config")

    sha = git(repo, "rev-parse", "HEAD").stdout.strip()
    (repo / ".dfs").mkdir()
    (repo / ".dfs" / "repo-map.md").write_text(f"---\ngenerated_at_sha: {sha}\n---\n# Map\n", encoding="utf-8")
    for index in range(3):
        (repo / f"f{index}.txt").write_text(f"{index}\n", encoding="utf-8", newline="\n")
        _commit(repo, f"feat: step {index}")

    rc, _, err = _check(repo, capsys, "--mode", "ci", "--only", "map-status")
    assert rc == 1
    assert "map-status" in err and "behind HEAD" in err


def test_ci_hygiene_detects_host_path(tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]) -> None:
    repo = init_git_repo(tmp_path / "hygiene")
    (repo / "docs").mkdir()
    (repo / "docs" / "old.md").write_text(f"Legacy path: {HOST_PATH}\n", encoding="utf-8", newline="\n")
    _commit(repo, "chore: seed legacy doc")

    rc, _, err = _check(repo, capsys, "--mode", "ci", "--only", "hygiene")
    assert rc == 1
    assert "[ABS_PATH]" in err


def test_hygiene_baseline_round_trip_and_ratchet_guard(
    tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = init_git_repo(tmp_path / "baseline")
    (repo / "docs").mkdir()
    (repo / "docs" / "old.md").write_text(f"Legacy path: {HOST_PATH}\n", encoding="utf-8", newline="\n")
    _commit(repo, "chore: seed legacy doc")

    assert _check(repo, capsys, "--emit-baseline")[0] == 0
    assert (repo / "data" / "repo_hygiene.json").is_file()
    _commit(repo, "chore: commit hygiene baseline")

    assert _check(repo, capsys, "--mode", "ci", "--only", "hygiene")[0] == 0
    assert _check(repo, capsys, "--mode", "ci", "--only", "hygiene", "--ratchet-guard")[0] == 0

    cfg_path = repo / "data" / "repo_hygiene.json"
    cfg = json.loads(cfg_path.read_text(encoding="utf-8"))
    cfg["ratchet"]["ABS_PATH|docs"] = 99
    cfg_path.write_text(json.dumps(cfg), encoding="utf-8")
    assert _check(repo, capsys, "--mode", "ci", "--only", "hygiene", "--ratchet-guard")[0] == 1


def test_ci_leak_scans_the_whole_tree(tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]) -> None:
    repo = init_git_repo(tmp_path / "leak_tree")
    (repo / "settings.py").write_text(f"KEY = '{SECRET}'\n", encoding="utf-8", newline="\n")
    _commit(repo, "feat: add settings")

    rc, _, err = _check(repo, capsys, "--mode", "ci", "--only", "leak")
    assert rc == 1
    assert "[LINE]" in err and "settings.py" in err


def test_ci_runs_all_steps_and_reports_the_failing_ones(
    tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = init_git_repo(tmp_path / "all")
    (repo / "settings.py").write_text(f"KEY = '{SECRET}'\nP = '{HOST_PATH}'\n", encoding="utf-8", newline="\n")
    _commit(repo, "feat: leaky")

    rc, _, err = _check(repo, capsys, "--mode", "ci")
    assert rc == 1
    summary = next(line for line in err.splitlines() if "ci gate failed" in line)
    assert "hygiene" in summary and "leak" in summary
    assert "structure" not in summary


def test_custom_leak_patterns_from_toml(tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]) -> None:
    repo = init_git_repo(tmp_path / "custom")
    write_dfs_toml(repo, command=["pytest", "-q"], extra='[leak]\nextra_patterns = ["INTERNAL-[0-9]{4}"]')
    (repo / "notes.md").write_text("id INTERNAL-1234\n", encoding="utf-8", newline="\n")
    _commit(repo, "chore: custom rule")

    rc, _, err = _check(repo, capsys, "--mode", "ci", "--only", "leak")
    assert rc == 1
    assert "[CUSTOM]" in err and "INTERNAL-1234" in err
