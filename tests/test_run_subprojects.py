"""Rootless test planning through the CLI boundary."""
from __future__ import annotations

import subprocess

import pytest

from conftest import git, init_git_repo, run_cli_inproc, write_dfs_toml
from dfs_cli import main, runner, subprojects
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


def forbid_discovery(monkeypatch):
    monkeypatch.setattr(main, "discover", lambda *_: pytest.fail("ordinary run performed discovery"))


@pytest.mark.parametrize("mixed", [False, True])
def test_bare_unconfigured_rootless_blocks_without_discovery(rootless, monkeypatch, capsys, mixed):
    if mixed:
        make_project(rootless, "web", "package.json", "{}")
    forbid_discovery(monkeypatch)
    monkeypatch.setattr(runner, "_spawn", lambda *_: pytest.fail("bare rootless run spawned an engine"))
    rc, _, err = run_cli_inproc(["-C", str(rootless), "run"], capsys)
    assert rc == 1
    assert "[BLOCK]" in err and "[NEXT]" in err and "--discover" in err
    assert "[tests].command" in err
    assert not state_path(rootless).exists()


def test_opt_in_discovery_lists_candidates_without_execution_or_writes(rootless, monkeypatch, capsys):
    make_project(rootless, "web", "package.json", "{}")
    make_project(rootless, "api", "pyproject.toml", "[project]\n")
    for ignored in ("fixtures/sample", "testdata/example", "node_modules/dep", "vendor/dep", ".hidden"):
        make_project(rootless, ignored, "package.json", "{}")
    before = git(rootless, "status", "--porcelain", "--untracked-files=all").stdout
    monkeypatch.setattr(runner, "_spawn", lambda *_: pytest.fail("discovery spawned an engine"))
    rc, out, err = run_cli_inproc(["-C", str(rootless), "run", "--discover"], capsys)
    assert rc == 0, err
    assert [line.strip() for line in out.splitlines() if line.startswith("  ")] == [
        "api (python)", "server (go)", "web (node)",
    ]
    assert "no tests executed" in out
    assert git(rootless, "status", "--porcelain", "--untracked-files=all").stdout == before
    assert not state_path(rootless).exists()


@pytest.mark.parametrize(("stdout", "code", "expected"), [
    ("ok  example.com/inner 0.01s\n", 0, 0),
    ("?   example.com/inner [no test files]\n", 0, 1),
    ("FAIL\texample.com/inner\n", 1, 1),
])
def test_scoped_go_uses_only_nearest_ancestors_without_receipt(
    rootless, monkeypatch, capsys, stdout, code, expected,
):
    make_project(rootless, "web", "package.json", "{}")
    make_project(rootless, "server/inner", "go.mod", "module example.com/inner\n")
    forbid_discovery(monkeypatch)

    def spawn(argv, root):
        assert argv == ["go", "-C", "server/inner", "test", "./..."]
        return subprocess.CompletedProcess(argv, code, stdout, "")

    monkeypatch.setattr(runner, "_spawn", spawn)
    rc, out, err = run_cli_inproc(["-C", str(rootless), "run", "server/inner/..."], capsys)
    assert rc == expected, err
    assert ("targeted pass" in out) is (expected == 0)
    assert not state_path(rootless).exists()


def test_explicit_command_preempts_discovery(rootless, monkeypatch, capsys):
    make_project(rootless, "web", "package.json", "{}")
    command = ["my-local-test-command"]
    write_dfs_toml(rootless, command=command)
    forbid_discovery(monkeypatch)

    def spawn(argv, root):
        assert argv == command
        return subprocess.CompletedProcess(argv, 0, "check passed\n", "")

    monkeypatch.setattr(runner, "_spawn", spawn)
    rc, _, err = run_cli_inproc(["-C", str(rootless), "run"], capsys)
    assert rc == 0, err
    assert load_state(rootless).target == "all"


def test_incomplete_discovery_blocks(rootless, monkeypatch, capsys):
    (rootless / "server" / "deep").mkdir()
    monkeypatch.setattr(subprojects, "_MAX_DEPTH", 1)
    monkeypatch.setattr(runner, "_spawn", lambda *_: pytest.fail("discovery spawned an engine"))
    rc, _, err = run_cli_inproc(["-C", str(rootless), "run", "--discover"], capsys)
    assert rc == 1 and "exceeded depth" in err and "[tests].command" in err
    assert not state_path(rootless).exists()


@pytest.mark.parametrize("incompatible", ["server/...", "--acceptance"])
def test_discovery_rejects_options_that_can_execute_tests(rootless, monkeypatch, capsys, incompatible):
    forbid_discovery(monkeypatch)
    rc, _, err = run_cli_inproc(["-C", str(rootless), "run", "--discover", incompatible], capsys)
    assert rc == 1 and "[BLOCK]" in err and "[NEXT]" in err
    assert not state_path(rootless).exists()
