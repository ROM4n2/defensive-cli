"""Full suite reuse must not confuse a local shortcut with fresh evidence."""
from __future__ import annotations

import subprocess

import pytest

from conftest import run_cli_inproc, write_dfs_toml
from dfs_cli import run_reuse, runner
from dfs_cli.state import load_state


@pytest.fixture
def go_checkout(git_repo, monkeypatch):
    monkeypatch.setattr(run_reuse, "probe_go_inputs", lambda *_: ["go 1.26 fixture"])
    for name in ("CI", "GITHUB_ACTIONS", "TF_BUILD", "BUILD_BUILDID"):
        monkeypatch.delenv(name, raising=False)
    (git_repo / "go.mod").write_bytes(b"module example.com/reuse\ngo 1.22\n")
    write_dfs_toml(git_repo, command=["go", "test", "./..."], extra="reuse_full = true\n")
    return git_repo


def _run(repo, capsys, *flags):
    return run_cli_inproc(["-C", str(repo), "run", *flags], capsys)


def _suite(monkeypatch, *outputs):
    calls = []
    results = iter(outputs)

    def spawn(argv, _root):
        calls.append(argv)
        code, out = next(results)
        return subprocess.CompletedProcess(argv, code, out, "")

    monkeypatch.setattr(runner, "_spawn", spawn)
    return calls


_GREEN = (0, "--- PASS: TestExample (0.00s)\nok  example.com/reuse 0.01s\n")


def test_same_inputs_reuse_original_timestamp_then_fresh_runs(go_checkout, capsys, monkeypatch):
    calls = _suite(monkeypatch, _GREEN, _GREEN)
    assert _run(go_checkout, capsys)[0] == 0
    original = load_state(go_checkout).verified_at
    rc, out, _ = _run(go_checkout, capsys)
    assert rc == 0 and out == f"reused: all @ tree {load_state(go_checkout).tree_hash[:10]} (not rerun)\n"
    assert load_state(go_checkout).verified_at == original
    assert len(calls) == 1
    assert _run(go_checkout, capsys, "--fresh")[0] == 0
    assert len(calls) == 2


def test_worktree_and_environment_changes_miss(go_checkout, capsys, monkeypatch):
    calls = _suite(monkeypatch, _GREEN, _GREEN, _GREEN)
    assert _run(go_checkout, capsys)[0] == 0
    (go_checkout / "main.go").write_bytes(b"package reuse\n")
    assert _run(go_checkout, capsys)[0] == 0
    monkeypatch.setenv("DFS_FIXTURE_MODE", "changed")
    assert _run(go_checkout, capsys)[0] == 0
    assert len(calls) == 3


def test_failure_revokes_previous_cache(go_checkout, capsys, monkeypatch):
    calls = _suite(monkeypatch, _GREEN, (1, "FAIL\n"), _GREEN)
    assert _run(go_checkout, capsys)[0] == 0
    assert _run(go_checkout, capsys, "--fresh")[0] == 1
    assert not load_state(go_checkout).verified
    assert _run(go_checkout, capsys)[0] == 0
    assert len(calls) == 3


def test_ci_never_reads_cache(go_checkout, capsys, monkeypatch):
    calls = _suite(monkeypatch, _GREEN, _GREEN)
    assert _run(go_checkout, capsys)[0] == 0
    monkeypatch.setenv("CI", "true")
    assert _run(go_checkout, capsys)[0] == 0
    assert len(calls) == 2


@pytest.mark.parametrize("output", ["ok  example.com/reuse [no tests to run]\n", "ok  example.com/reuse 0.01s\n"])
def test_no_positive_test_evidence_is_never_cached(go_checkout, capsys, monkeypatch, output):
    calls = _suite(monkeypatch, (0, output), (0, output))
    _run(go_checkout, capsys)
    _run(go_checkout, capsys)
    assert len(calls) == 2
    assert not (go_checkout / ".git" / run_reuse.CACHE_NAME).exists()


def test_targeted_and_corrupt_results_do_not_hit(go_checkout, capsys, monkeypatch):
    calls = _suite(monkeypatch, _GREEN, _GREEN, _GREEN)
    assert _run(go_checkout, capsys, ".")[0] == 0
    cache = go_checkout / ".git" / run_reuse.CACHE_NAME
    assert not cache.exists()
    assert _run(go_checkout, capsys)[0] == 0
    cache.write_bytes(b"{broken")
    assert _run(go_checkout, capsys)[0] == 0
    assert len(calls) == 3


def test_selector_command_never_hits(go_checkout, capsys, monkeypatch):
    calls = _suite(monkeypatch, _GREEN, _GREEN, _GREEN)
    assert _run(go_checkout, capsys)[0] == 0
    write_dfs_toml(go_checkout, command=["go", "test", "-run", "TestExample", "./..."], extra="reuse_full = true\n")
    assert _run(go_checkout, capsys)[0] == 0
    assert _run(go_checkout, capsys)[0] == 0
    assert calls[1:] == [["go", "test", "-run", "TestExample", "./..."]] * 2
