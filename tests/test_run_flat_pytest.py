"""Verify zero-config flat pytest repositories through the CLI boundary."""
from __future__ import annotations

import pytest

from conftest import git, run_cli_inproc
from dfs_cli import runner
from dfs_cli.state import load_state, state_path


def _write(repo, name, contents):
    (repo / name).write_text(contents, encoding="utf-8", newline="\n")


def _flat_project(repo):
    _write(repo, "calc.py", "def square(n): return n * n\n")
    _write(repo, "test_calc.py", "from calc import square\ndef test_negative(): assert square(-3) == 9\n")


def _run(repo, capsys, *args):
    return run_cli_inproc(["-C", str(repo), "run", *args], capsys)


def test_bare_run_writes_receipt_that_stop_accepts(git_repo, capsys):
    _flat_project(git_repo)
    assert run_cli_inproc(["-C", str(git_repo), "install", "--agent", "pi"], capsys)[0] == 0
    rc, _, err = run_cli_inproc(["-C", str(git_repo), "check", "--mode", "stop"], capsys)
    assert rc == 1 and "verified tree" in err
    before = git(git_repo, "status", "--porcelain").stdout
    rc, out, err = _run(git_repo, capsys)
    assert rc == 0, err
    assert "verified: all" in out
    assert load_state(git_repo).target == "all"
    assert run_cli_inproc(["-C", str(git_repo), "check", "--mode", "stop"], capsys)[0] == 0
    assert not (git_repo / ".dfs.toml").exists()
    assert git(git_repo, "status", "--porcelain").stdout == before


def test_dirty_targets_cannot_hide_other_failing_tests(git_repo, capsys):
    _flat_project(git_repo)
    _write(git_repo, "other_test.py", "def test_failure(): assert False\n")
    git(git_repo, "add", "other_test.py")
    assert git(git_repo, "commit", "-m", "add a failing test").returncode == 0
    rc, out, err = _run(git_repo, capsys, "test_calc.py")
    assert rc == 0 and "targeted pass" in out, err
    assert not state_path(git_repo).exists()
    rc, out, err = _run(git_repo, capsys)
    assert rc == 1 and "test_failure" in out and "[BLOCK]" in err
    assert not state_path(git_repo).exists()


def test_discovery_reports_flat_suite_without_running(git_repo, capsys, monkeypatch):
    _flat_project(git_repo)
    monkeypatch.setattr(runner, "_spawn", lambda *_: pytest.fail("discover executed tests"))
    before = git(git_repo, "status", "--porcelain").stdout
    rc, out, err = _run(git_repo, capsys, "--discover")
    assert rc == 0, err
    assert "flat pytest" in out and "[NEXT] run `dfs-cli run`" in out
    assert not state_path(git_repo).exists()
    assert git(git_repo, "status", "--porcelain").stdout == before


@pytest.mark.parametrize("layout", ["empty", "mixed", "root-go", "ignored", "unknown-directory"])
def test_ambiguous_and_missing_entries_do_not_execute(git_repo, capsys, monkeypatch, layout):
    if layout != "empty":
        _flat_project(git_repo)
    if layout == "mixed":
        (git_repo / "server").mkdir()
        (git_repo / "web").mkdir()
        _write(git_repo, "server/go.mod", "module example.com/server\n")
        _write(git_repo, "web/package.json", "{}\n")
    if layout == "root-go":
        _write(git_repo, "main.go", "package main\n")
    if layout == "ignored":
        _write(git_repo, ".gitignore", "test_calc.py\n")
    if layout == "unknown-directory":
        (git_repo / "modules").mkdir()
    monkeypatch.setattr(runner, "_spawn", lambda *_: pytest.fail("ambiguous run started an engine"))
    rc, _, err = _run(git_repo, capsys)
    assert rc == 1 and "[tests].command" in err
    if layout == "empty":
        assert "--discover" not in err
    assert not state_path(git_repo).exists()


def test_zero_collected_tests_never_record(git_repo, capsys):
    _write(git_repo, "test_empty.py", "# no test functions\n")
    rc, _, err = _run(git_repo, capsys)
    assert rc == 1 and "collected nothing" in err
    assert not state_path(git_repo).exists()


def test_environment_selectors_cannot_sign_flat_suite(git_repo, capsys, monkeypatch):
    _flat_project(git_repo)
    monkeypatch.setenv("PYTEST_ADDOPTS", "-k negative")
    monkeypatch.setattr(runner, "_spawn", lambda *_: pytest.fail("partial selector reached pytest"))
    rc, _, err = _run(git_repo, capsys)
    assert rc == 1 and "PYTEST_ADDOPTS" in err
    assert not state_path(git_repo).exists()
