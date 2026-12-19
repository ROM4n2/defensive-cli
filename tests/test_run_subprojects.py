"""Rootless test planning through the CLI boundary; no external tools needed."""
from __future__ import annotations

import subprocess

import pytest

from conftest import git, init_git_repo, run_cli_inproc, write_dfs_toml
from dfs_cli import runner, subprojects
from dfs_cli.state import load_state, state_path


def make_project(repo, relative, manifest, content):
    folder = repo / relative
    folder.mkdir(parents=True, exist_ok=True)
    (folder / manifest).write_text(content, encoding="utf-8", newline="\n")
    return folder


@pytest.fixture
def rootless(tmp_path):
    repo = init_git_repo(tmp_path / "rootless")
    make_project(repo, "server", "go.mod", "module example.com/server\n")
    git(repo, "add", ".")
    git(repo, "commit", "-m", "rootless project")
    return repo


@pytest.mark.parametrize(("code", "output", "expected"), [
    (0, "ok  example.com/server 0.01s\n", 0),
    (0, "?   example.com/server [no test files]\n", 1),
    (1, "FAIL\texample.com/server\n", 1),
])
def test_single_go_runs_only_real_go_plan(rootless, monkeypatch, capsys, code, output, expected):
    for ignored in ("fixtures/sample", "testdata/example", "node_modules/dep", "vendor/dep", ".hidden"):
        make_project(rootless, ignored, "package.json", "{}")
    calls = []

    def spawn(argv, root):
        calls.append(argv)
        return subprocess.CompletedProcess(argv, code, output, "")

    monkeypatch.setattr(runner, "_spawn", spawn)
    rc, _, err = run_cli_inproc(["-C", str(rootless), "run"], capsys)
    assert rc == expected, err
    assert calls == [["go", "-C", "server", "test", "./..."]]
    assert state_path(rootless).exists() is (expected == 0)
    if expected == 0:
        assert load_state(rootless).target == "all"
    else:
        assert "[BLOCK]" in err and "[NEXT]" in err


@pytest.mark.parametrize(("manifest", "engine"), [("package.json", "node"), ("go.mod", "go"),
                                                  ("pyproject.toml", "python")])
def test_ambiguous_discovery_blocks_before_spawning(rootless, monkeypatch, capsys, manifest, engine):
    make_project(rootless, "web", manifest, "{}")
    monkeypatch.setattr(runner, "_spawn", lambda *_: pytest.fail("ambiguous run spawned a test engine"))
    rc, _, err = run_cli_inproc(["-C", str(rootless), "run"], capsys)
    assert rc == 1
    assert "server (go)" in err and f"web ({engine})" in err
    assert "[BLOCK]" in err and "[NEXT]" in err and "[tests].command" in err
    assert not state_path(rootless).exists()


def test_scoped_go_target_disambiguates_without_a_full_receipt(rootless, monkeypatch, capsys):
    make_project(rootless, "web", "package.json", "{}")
    make_project(rootless, "server/inner", "go.mod", "module example.com/inner\n")

    def spawn(argv, root):
        assert argv == ["go", "-C", "server/inner", "test", "./..."]
        return subprocess.CompletedProcess(argv, 0, "ok  example.com/inner 0.01s\n", "")

    monkeypatch.setattr(runner, "_spawn", spawn)
    rc, out, err = run_cli_inproc(["-C", str(rootless), "run", "server/inner/..."], capsys)
    assert rc == 0, err
    assert "targeted pass" in out
    assert not state_path(rootless).exists()


def test_explicit_command_preempts_discovery(rootless, monkeypatch, capsys):
    make_project(rootless, "web", "package.json", "{}")
    command = ["my-local-test-command"]
    write_dfs_toml(rootless, command=command)

    def spawn(argv, root):
        assert argv == command
        return subprocess.CompletedProcess(argv, 0, "check passed\n", "")

    monkeypatch.setattr(runner, "discover", lambda *_: pytest.fail("explicit command inspected subprojects"))
    monkeypatch.setattr(runner, "_spawn", spawn)
    rc, _, err = run_cli_inproc(["-C", str(rootless), "run"], capsys)
    assert rc == 0, err
    assert load_state(rootless).target == "all"


def test_incomplete_scan_blocks_even_with_one_candidate(rootless, monkeypatch, capsys):
    (rootless / "server" / "deep").mkdir()
    monkeypatch.setattr(subprojects, "_MAX_DEPTH", 1)
    monkeypatch.setattr(runner, "_spawn", lambda *_: pytest.fail("incomplete scan spawned a test engine"))
    rc, _, err = run_cli_inproc(["-C", str(rootless), "run"], capsys)
    assert rc == 1 and "exceeded depth" in err and "[tests].command" in err
    assert not state_path(rootless).exists()
