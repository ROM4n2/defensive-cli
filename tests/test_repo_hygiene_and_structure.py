"""Tests for `dfs-cli repo hygiene` and `dfs-cli repo structure` (checks, ratchets, --no-git, JSON)."""
from __future__ import annotations

import json
import pathlib

import pytest

from conftest import git, init_git_repo, run_cli_inproc


def test_hygiene_detects_violations_and_ratchet_guard(
    tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = init_git_repo(tmp_path / "hyg_repo")
    (repo / ".gitattributes").write_text(".githooks/** text eol=lf\n*.sh text eol=lf\n", encoding="utf-8")
    (repo / "docs").mkdir()
    host_p = "D:/" + "Code/legacy/file.py"
    (repo / "docs" / "old.md").write_text(f"Legacy path: {host_p}\n", encoding="utf-8")
    git(repo, "add", "-A")
    git(repo, "commit", "-m", "chore: seed legacy doc")

    # Raw audit fails on ABS_PATH
    rc, _, err = run_cli_inproc(["-C", str(repo), "repo", "hygiene", "--all"], capsys)
    assert rc == 1 and "[ABS_PATH]" in err

    # Self-measure baseline -> passes audit & ratchet-guard
    assert run_cli_inproc(["-C", str(repo), "repo", "hygiene", "--emit-baseline"], capsys)[0] == 0
    git(repo, "add", "data/repo_hygiene.json")
    git(repo, "commit", "-m", "chore: commit hygiene baseline")
    assert run_cli_inproc(["-C", str(repo), "repo", "hygiene", "--all"], capsys)[0] == 0
    assert run_cli_inproc(["-C", str(repo), "repo", "hygiene", "--ratchet-guard"], capsys)[0] == 0

    # New host path in unlisted `src/` bucket fails even with docs/ baseline
    (repo / "src").mkdir()
    (repo / "src" / "app.py").write_text(f"P = '{host_p}'\n", encoding="utf-8")
    git(repo, "add", "src/app.py")
    rc_new, _, err_new = run_cli_inproc(["-C", str(repo), "repo", "hygiene", "--staged"], capsys)
    assert rc_new == 1 and "[ABS_PATH]" in err_new

    # Raising bucket trips --ratchet-guard
    cfg_path = repo / "data" / "repo_hygiene.json"
    cfg = json.loads(cfg_path.read_text(encoding="utf-8"))
    cfg["ratchet"]["ABS_PATH|docs"] = 99
    cfg_path.write_text(json.dumps(cfg), encoding="utf-8")
    assert run_cli_inproc(["-C", str(repo), "repo", "hygiene", "--ratchet-guard"], capsys)[0] == 1

    # Malformed config exits 2
    cfg_path.write_text("{bad json", encoding="utf-8")
    assert run_cli_inproc(["-C", str(repo), "repo", "hygiene", "--all"], capsys)[0] == 2


def test_hygiene_no_git_mode_and_json_output(tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]) -> None:
    plain = tmp_path / "plain_tree"
    plain.mkdir()
    (plain / "ok.py").write_text("def add(a: int, b: int) -> int:\n    return a + b\n", encoding="utf-8")
    rc, out, _ = run_cli_inproc(["-C", str(plain), "repo", "hygiene", "--no-git", "--json"], capsys)
    assert rc == 0
    payload = json.loads(out)
    assert payload["verdict"] == "pass"
    assert payload["files_checked"] == 1


def test_structure_detects_cycle_stub_nest_and_ratchet(
    tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = init_git_repo(tmp_path / "str_repo")
    pkg = repo / "pkg"
    pkg.mkdir()
    (pkg / "__init__.py").write_text("", encoding="utf-8")
    (pkg / "a.py").write_text("import pkg.b\n\ndef f():\n    pass\n", encoding="utf-8")
    (pkg / "b.py").write_text("import pkg.a\n\ndef g():\n    return 1\n", encoding="utf-8")
    git(repo, "add", "-A")
    git(repo, "commit", "-m", "feat: seed cycle and stub")

    rc, _, err = run_cli_inproc(["-C", str(repo), "repo", "structure", "--all"], capsys)
    assert rc == 1
    assert "[CYCLE]" in err and "[STUB]" in err

    # Emit baseline -> audit passes, JSON output valid, ratchet-guard enforces no increase
    assert run_cli_inproc(["-C", str(repo), "repo", "structure", "--emit-baseline"], capsys)[0] == 0
    git(repo, "add", "data/repo_structure.json")
    git(repo, "commit", "-m", "chore: structure baseline")
    rc_json, out_json, _ = run_cli_inproc(["-C", str(repo), "repo", "structure", "--json"], capsys)
    assert rc_json == 0
    data = json.loads(out_json)
    assert data["verdict"] == "pass"
    assert data["findings_tolerated"] >= 2
    assert run_cli_inproc(["-C", str(repo), "repo", "structure", "--ratchet-guard"], capsys)[0] == 0
