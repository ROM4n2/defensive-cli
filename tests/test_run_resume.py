"""Opt-in shard resume (pytest files / Go packages) and soft run timeouts."""
from __future__ import annotations

import json
import pathlib
import subprocess
import sys
import time

import pytest

from conftest import git, init_git_repo, python_snippet, run_cli_inproc, toml_array
from dfs_cli import runner
from dfs_cli.common import gitops
from dfs_cli.config import ConfigError, load_config
from dfs_cli.run_progress import (
    load_progress,
    load_progress_evidence,
    progress_path,
    save_progress,
)
from dfs_cli.state import load_state, state_path

PYTEST_CMD = [sys.executable, "-m", "pytest", "-q"]


def _write_cfg(
    repo: pathlib.Path, command: list[str], *, resume: bool = False, timeout_s: int = 0
) -> None:
    lines = ["[tests]", f"command = {toml_array(command)}"]
    if resume:
        lines.append("resume = true")
    if timeout_s:
        lines.append(f"run_timeout_s = {timeout_s}")
    (repo / ".dfs.toml").write_text("\n".join(lines) + "\n", encoding="utf-8", newline="\n")


def _commit_all(repo: pathlib.Path, message: str = "chore: fixture") -> None:
    assert git(repo, "add", "-A").returncode == 0
    assert git(repo, "commit", "-m", message).returncode == 0


def _pytest_repo(
    tmp_path: pathlib.Path, *, resume: bool = True, timeout_s: int = 1
) -> pathlib.Path:
    repo = init_git_repo(tmp_path / "resume pytest")
    tests = repo / "tests"
    tests.mkdir()
    (tests / "test_a.py").write_text("def test_a():\n    assert True\n", encoding="utf-8", newline="\n")
    (tests / "test_b.py").write_text("def test_b():\n    assert True\n", encoding="utf-8", newline="\n")
    (repo / "app.py").write_text("VALUE = 1\n", encoding="utf-8", newline="\n")
    _write_cfg(repo, PYTEST_CMD, resume=resume, timeout_s=timeout_s)
    _commit_all(repo)
    return repo


def _pytest_fake(
    calls: list[list[str]], *, state: dict[str, bool]
) -> object:
    def fake(argv: list[str], root: pathlib.Path, *, deadline: float | None = None) -> subprocess.CompletedProcess[str]:
        calls.append(list(argv))
        if "--collect-only" in argv:
            return subprocess.CompletedProcess(
                argv, 0, "tests/test_a.py::test_a\ntests/test_b.py::test_b\n2 tests collected\n", ""
            )
        shard = argv[-1]
        if shard == "tests/test_a.py":
            if state.get("skip_a"):
                return subprocess.CompletedProcess(argv, 0, "1 skipped in 0.01s\n", "")
            return subprocess.CompletedProcess(argv, 0, "1 passed in 0.01s\n", "")
        if shard == "tests/test_b.py":
            if state.get("timeout_b"):
                raise runner._SoftTimeout(
                    subprocess.CompletedProcess(argv, 1, "test_b starting...\n", "")
                )
            if state.get("fail_b"):
                return subprocess.CompletedProcess(argv, 1, "FAILED tests/test_b.py::test_b\n", "")
            if state.get("skip_b"):
                return subprocess.CompletedProcess(argv, 0, "1 skipped in 0.01s\n", "")
            return subprocess.CompletedProcess(argv, 0, "1 passed in 0.01s\n", "")
        raise AssertionError(f"unexpected argv: {argv}")

    return fake


def _shard_calls(calls: list[list[str]]) -> list[list[str]]:
    return [argv for argv in calls if "--collect-only" not in argv]


def test_resume_pytest_skips_completed_shards_after_soft_timeout(
    tmp_path: pathlib.Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = _pytest_repo(tmp_path)
    calls: list[list[str]] = []
    state = {"timeout_b": True}
    monkeypatch.setattr(runner, "_spawn", _pytest_fake(calls, state=state))

    rc, out, err = run_cli_inproc(["-C", str(repo), "run"], capsys)
    assert rc == 1
    assert "[RUN] completed shards (1/2): tests/test_a.py" in err
    assert "[RUN] pending shards (1): tests/test_b.py" in err
    assert "[BLOCK] run: soft timeout after 1s" in err and "1/2 shard(s) completed" in err
    assert "[NEXT]" in err
    assert "test_b starting..." in out
    assert not state_path(repo).exists()
    progress = progress_path(repo)
    assert progress is not None and progress.is_file()
    payload = json.loads(progress.read_text(encoding="utf-8"))
    assert payload["completed"] == ["tests/test_a.py"]
    assert payload["evidence"] == {"tests/test_a.py": 1}
    assert payload["tree_hash"] == gitops.worktree_tree_hash(repo)
    assert payload["command"] == PYTEST_CMD

    state["timeout_b"] = False
    calls.clear()
    rc, out, err = run_cli_inproc(["-C", str(repo), "run"], capsys)
    assert rc == 0, out + err
    assert "resume: skipping 1/2 completed shard(s): tests/test_a.py" in err
    assert "shard passed: tests/test_b.py (2/2)" in err
    assert _shard_calls(calls) == [[*PYTEST_CMD, "tests/test_b.py"]]
    assert "verified: all @ tree " in out
    assert load_state(repo).tree_hash
    assert not progress.exists()


def test_resume_pytest_keeps_progress_when_a_shard_fails(
    tmp_path: pathlib.Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = _pytest_repo(tmp_path, timeout_s=0)
    calls: list[list[str]] = []
    monkeypatch.setattr(runner, "_spawn", _pytest_fake(calls, state={"fail_b": True}))

    rc, out, err = run_cli_inproc(["-C", str(repo), "run"], capsys)
    assert rc == 1
    assert "[BLOCK] run: test shard(s) failed: tests/test_b.py (exit 1)." in err
    assert "[NEXT]" in err
    assert "FAILED tests/test_b.py::test_b" in out
    assert load_progress(repo, gitops.worktree_tree_hash(repo), PYTEST_CMD) == ["tests/test_a.py"]
    assert not state_path(repo).exists()


def test_resume_pytest_skipped_only_blocks_without_progress(
    tmp_path: pathlib.Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = _pytest_repo(tmp_path, timeout_s=0)
    calls: list[list[str]] = []
    monkeypatch.setattr(runner, "_spawn", _pytest_fake(calls, state={"skip_a": True, "skip_b": True}))
    for attempt in (1, 2):
        rc, _, err = run_cli_inproc(["-C", str(repo), "run"], capsys)
        assert rc == 1
        assert "[BLOCK] run: zero test cases executed — every collected test was skipped/deselected." in err
        assert "[NEXT] point the target at real tests; an empty run is not a pass." in err
        assert "shard passed" not in err and "resume: skipping" not in err
        assert _shard_calls(calls) == [[*PYTEST_CMD, "tests/test_a.py"], [*PYTEST_CMD, "tests/test_b.py"]]
        assert not progress_path(repo).exists() and not state_path(repo).exists()
        calls.clear()


def test_run_progress_evidence_wire_format_and_legacy_read(tmp_path: pathlib.Path) -> None:
    repo = _pytest_repo(tmp_path, timeout_s=0)
    tree = gitops.worktree_tree_hash(repo)
    path = progress_path(repo)
    assert tree is not None and path is not None
    assert save_progress(
        repo, tree, PYTEST_CMD, ["a", "b", "a"], evidence={"a": 2, "b": 0, "c": 3}
    )
    payload = json.loads(path.read_text(encoding="utf-8"))
    assert payload["completed"] == ["a", "b"]
    assert payload["evidence"] == {"a": 2}
    assert load_progress_evidence(repo, tree, PYTEST_CMD) == (["a", "b"], {"a": 2})
    assert save_progress(repo, tree, PYTEST_CMD, ["a"])
    payload = json.loads(path.read_text(encoding="utf-8"))
    assert "evidence" not in payload
    legacy = {"schema_version": "1", "tree_hash": tree, "command": PYTEST_CMD, "completed": ["a"]}
    path.write_text(json.dumps(legacy) + "\n", encoding="utf-8")
    assert load_progress_evidence(repo, tree, PYTEST_CMD) == (["a"], {})
    legacy["evidence"] = {"a": "1", "b": 2}
    path.write_text(json.dumps(legacy) + "\n", encoding="utf-8")
    assert load_progress_evidence(repo, tree, PYTEST_CMD) == (["a"], {})


def test_resume_pytest_mixed_suite_signs_with_partial_evidence(
    tmp_path: pathlib.Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = _pytest_repo(tmp_path, timeout_s=0)
    calls: list[list[str]] = []
    monkeypatch.setattr(runner, "_spawn", _pytest_fake(calls, state={"skip_b": True}))
    rc, out, err = run_cli_inproc(["-C", str(repo), "run"], capsys)
    assert rc == 0, out + err
    assert "[RUN] shard passed: tests/test_a.py (1/2)" in err
    assert "shard passed: tests/test_b.py" not in err
    assert "verified: all @ tree " in out
    assert load_state(repo).tree_hash
    assert not progress_path(repo).exists()


def test_resume_pytest_trusted_progress_with_skipped_pending_shard_signs(
    tmp_path: pathlib.Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = _pytest_repo(tmp_path, timeout_s=0)
    tree = gitops.worktree_tree_hash(repo)
    assert tree is not None
    assert save_progress(repo, tree, PYTEST_CMD, ["tests/test_a.py"], evidence={"tests/test_a.py": 1})
    calls: list[list[str]] = []
    monkeypatch.setattr(runner, "_spawn", _pytest_fake(calls, state={"skip_b": True}))
    rc, out, err = run_cli_inproc(["-C", str(repo), "run"], capsys)
    assert rc == 0, out + err
    assert "resume: skipping 1/2 completed shard(s): tests/test_a.py" in err
    assert "shard passed" not in err
    assert _shard_calls(calls) == [[*PYTEST_CMD, "tests/test_b.py"]]
    assert "verified: all @ tree " in out
    assert load_state(repo).tree_hash
    assert not progress_path(repo).exists()


def test_resume_pytest_legacy_progress_rechecks_passing_shards(
    tmp_path: pathlib.Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = _pytest_repo(tmp_path, timeout_s=0)
    tree = gitops.worktree_tree_hash(repo)
    assert tree is not None
    assert save_progress(repo, tree, PYTEST_CMD, ["tests/test_a.py", "tests/test_b.py"])
    calls: list[list[str]] = []
    monkeypatch.setattr(runner, "_spawn", _pytest_fake(calls, state={}))
    rc, out, err = run_cli_inproc(["-C", str(repo), "run"], capsys)
    assert rc == 0, out + err
    assert "resume: skipping" not in err
    assert _shard_calls(calls) == [[*PYTEST_CMD, "tests/test_a.py"], [*PYTEST_CMD, "tests/test_b.py"]]
    assert "shard passed: tests/test_a.py (1/2)" in err
    assert "shard passed: tests/test_b.py (2/2)" in err
    assert "verified: all @ tree " in out
    assert not progress_path(repo).exists()


def test_resume_pytest_legacy_skipped_progress_consumed_and_blocks_twice(
    tmp_path: pathlib.Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = _pytest_repo(tmp_path, timeout_s=0)
    tree = gitops.worktree_tree_hash(repo)
    assert tree is not None
    assert save_progress(repo, tree, PYTEST_CMD, ["tests/test_a.py", "tests/test_b.py"])
    calls: list[list[str]] = []
    monkeypatch.setattr(runner, "_spawn", _pytest_fake(calls, state={"skip_a": True, "skip_b": True}))
    for _attempt in (1, 2):
        rc, _, err = run_cli_inproc(["-C", str(repo), "run"], capsys)
        assert rc == 1
        assert "[BLOCK] run: zero test cases executed — every collected test was skipped/deselected." in err
        assert "resume: skipping" not in err and "shard passed" not in err
        assert _shard_calls(calls) == [[*PYTEST_CMD, "tests/test_a.py"], [*PYTEST_CMD, "tests/test_b.py"]]
        assert not progress_path(repo).exists() and not state_path(repo).exists()
        calls.clear()


def test_resume_pytest_empty_output_without_evidence_blocks(
    tmp_path: pathlib.Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = _pytest_repo(tmp_path, timeout_s=0)

    def fake(argv: list[str], root: pathlib.Path, *, deadline: float | None = None) -> subprocess.CompletedProcess[str]:
        if "--collect-only" in argv:
            return subprocess.CompletedProcess(argv, 0, "tests/test_a.py::test_a\n2 tests collected\n", "")
        return subprocess.CompletedProcess(argv, 0, "", "")

    monkeypatch.setattr(runner, "_spawn", fake)
    rc, _, err = run_cli_inproc(["-C", str(repo), "run"], capsys)
    assert rc == 1
    assert "[BLOCK] run: zero test cases executed — no positive test evidence." in err
    assert "shard passed" not in err and "resume: skipping" not in err
    assert not progress_path(repo).exists() and not state_path(repo).exists()


def test_resume_pytest_reuses_fully_completed_progress_without_running_tests(
    tmp_path: pathlib.Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = _pytest_repo(tmp_path, timeout_s=0)
    tree = gitops.worktree_tree_hash(repo)
    assert tree is not None
    assert save_progress(
        repo, tree, PYTEST_CMD, ["tests/test_a.py", "tests/test_b.py"],
        evidence={"tests/test_a.py": 1, "tests/test_b.py": 1},
    )
    calls: list[list[str]] = []
    monkeypatch.setattr(runner, "_spawn", _pytest_fake(calls, state={}))

    rc, out, err = run_cli_inproc(["-C", str(repo), "run"], capsys)
    assert rc == 0, out + err
    assert _shard_calls(calls) == []
    assert "resume: skipping 2/2 completed shard(s)" in err
    assert "verified: all @ tree " in out
    assert load_state(repo).tree_hash
    assert not progress_path(repo).exists()


def test_resume_pytest_invalidates_progress_after_tree_change(
    tmp_path: pathlib.Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = _pytest_repo(tmp_path)
    calls: list[list[str]] = []
    state = {"timeout_b": True}
    monkeypatch.setattr(runner, "_spawn", _pytest_fake(calls, state=state))
    assert run_cli_inproc(["-C", str(repo), "run"], capsys)[0] == 1

    (repo / "app.py").write_text("VALUE = 2\n", encoding="utf-8", newline="\n")
    state["timeout_b"] = False
    calls.clear()
    rc, out, err = run_cli_inproc(["-C", str(repo), "run"], capsys)
    assert rc == 0, out + err
    assert [argv[-1] for argv in _shard_calls(calls)] == ["tests/test_a.py", "tests/test_b.py"]
    assert "resume: skipping" not in err
    assert "verified: all @ tree " in out
    assert not progress_path(repo).exists()


def test_resume_pytest_derived_changed_tests_skip_collection(
    tmp_path: pathlib.Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = _pytest_repo(tmp_path, timeout_s=0)
    test_a = repo / "tests" / "test_a.py"
    test_a.write_text("def test_a():\n    assert True\n\ndef test_a2():\n    assert 1\n",
                      encoding="utf-8", newline="\n")
    calls: list[list[str]] = []
    monkeypatch.setattr(runner, "_spawn", _pytest_fake(calls, state={}))

    rc, out, err = run_cli_inproc(["-C", str(repo), "run"], capsys)
    assert rc == 0, out + err
    assert calls and all("--collect-only" not in argv for argv in calls)
    assert _shard_calls(calls) == [[*PYTEST_CMD, "tests/test_a.py"]]
    assert "verified: tests/test_a.py @ tree " in out
    assert not progress_path(repo).exists()


def test_resume_pytest_discovery_failure_blocks(
    tmp_path: pathlib.Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = _pytest_repo(tmp_path, timeout_s=0)

    def fake(argv: list[str], root: pathlib.Path, *, deadline: float | None = None) -> subprocess.CompletedProcess[str]:
        return subprocess.CompletedProcess(argv, 2, "ERROR collecting tests/test_a.py\n", "")

    monkeypatch.setattr(runner, "_spawn", fake)
    rc, out, err = run_cli_inproc(["-C", str(repo), "run"], capsys)
    assert rc == 1
    assert "ERROR collecting tests/test_a.py" in out
    assert "during test discovery" in err
    assert "[BLOCK]" in err and "[NEXT]" in err
    assert not state_path(repo).exists()


def test_resume_pytest_empty_collection_blocks(
    tmp_path: pathlib.Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = _pytest_repo(tmp_path, timeout_s=0)

    def fake(argv: list[str], root: pathlib.Path, *, deadline: float | None = None) -> subprocess.CompletedProcess[str]:
        return subprocess.CompletedProcess(argv, 0, "no tests ran in 0.01s\n", "")

    monkeypatch.setattr(runner, "_spawn", fake)
    rc, _, err = run_cli_inproc(["-C", str(repo), "run"], capsys)
    assert rc == 1
    assert "zero test cases executed — pytest collected nothing" in err
    assert "[NEXT]" in err
    assert not state_path(repo).exists()


def test_soft_timeout_without_resume_kills_engine_and_blocks(
    tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = init_git_repo(tmp_path / "soft timeout")
    command = python_snippet("import time\nprint('partial-work', flush=True)\ntime.sleep(10)")
    _write_cfg(repo, command, timeout_s=1)
    _commit_all(repo)

    started = time.monotonic()
    rc, out, err = run_cli_inproc(["-C", str(repo), "run"], capsys)
    elapsed = time.monotonic() - started

    assert rc == 1
    assert elapsed < 6
    assert "partial-work" in out
    assert "[BLOCK] run: soft timeout after 1s." in err
    assert "[NEXT]" in err
    assert "verified:" not in out
    assert not state_path(repo).exists()


def test_resume_go_packages_across_nested_modules(
    tmp_path: pathlib.Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = init_git_repo(tmp_path / "resume go")
    (repo / "go.mod").write_text("module example.com/demo\n\ngo 1.22\n", encoding="utf-8", newline="\n")
    (repo / "main_test.go").write_text("package demo\n", encoding="utf-8", newline="\n")
    desktop = repo / "desktop"
    bridge = desktop / "bridge"
    bridge.mkdir(parents=True)
    (desktop / "go.mod").write_text("module example.com/demo/desktop\n\ngo 1.22\n",
                                    encoding="utf-8", newline="\n")
    (bridge / "bridge_test.go").write_text("package bridge\n", encoding="utf-8", newline="\n")
    _write_cfg(repo, ["go", "test", "./..."], resume=True, timeout_s=1)
    _commit_all(repo)

    calls: list[list[str]] = []
    state = {"timeout_bridge": True}

    def fake(argv: list[str], root: pathlib.Path, *, deadline: float | None = None) -> subprocess.CompletedProcess[str]:
        calls.append(list(argv))
        if "list" in argv:
            if "-C" in argv:
                return subprocess.CompletedProcess(argv, 0, "example.com/demo/desktop/bridge\n", "")
            return subprocess.CompletedProcess(argv, 0, "example.com/demo\n", "")
        pkg = argv[-1]
        if pkg == "example.com/demo":
            return subprocess.CompletedProcess(argv, 0, "ok  \texample.com/demo\t0.01s\n", "")
        if pkg == "example.com/demo/desktop/bridge":
            if state["timeout_bridge"]:
                raise runner._SoftTimeout(
                    subprocess.CompletedProcess(argv, 1, "--- FAIL: TestBridge\n", "")
                )
            return subprocess.CompletedProcess(argv, 0, "ok  \texample.com/demo/desktop/bridge\t0.01s\n", "")
        raise AssertionError(f"unexpected argv: {argv}")

    monkeypatch.setattr(runner, "_spawn", fake)
    rc, out, err = run_cli_inproc(["-C", str(repo), "run"], capsys)
    assert rc == 1
    assert "[RUN] completed shards (1/2): example.com/demo" in err
    assert "[RUN] pending shards (1): example.com/demo/desktop/bridge" in err
    assert "[BLOCK] run: soft timeout after 1s" in err
    assert "TestBridge" in out
    test_calls = [argv for argv in calls if "list" not in argv]
    assert test_calls == [
        ["go", "test", "example.com/demo"],
        ["go", "-C", "desktop", "test", "example.com/demo/desktop/bridge"],
    ]

    state["timeout_bridge"] = False
    calls.clear()
    rc, out, err = run_cli_inproc(["-C", str(repo), "run"], capsys)
    assert rc == 0, out + err
    assert "resume: skipping 1/2 completed shard(s): example.com/demo" in err
    assert "== go package example.com/demo/desktop/bridge ==" in out
    assert [argv for argv in calls if "list" not in argv] == [
        ["go", "-C", "desktop", "test", "example.com/demo/desktop/bridge"]
    ]
    assert "verified: all @ tree " in out
    assert not progress_path(repo).exists()


@pytest.mark.parametrize(
    "extra,message",
    [
        ("resume = 'yes'", "tests.resume must be a boolean"),
        ("run_timeout_s = -1", "tests.run_timeout_s must be >= 0"),
        ("run_timeout_s = true", "tests.run_timeout_s must be an integer"),
    ],
)
def test_config_validates_resume_and_timeout(tmp_path: pathlib.Path, extra: str, message: str) -> None:
    repo = tmp_path / "cfg"
    repo.mkdir()
    (repo / ".dfs.toml").write_text(
        f"[tests]\ncommand = {toml_array(PYTEST_CMD)}\n{extra}\n", encoding="utf-8", newline="\n"
    )
    with pytest.raises(ConfigError, match=message):
        load_config(repo)


def test_config_reads_resume_and_timeout(tmp_path: pathlib.Path) -> None:
    repo = tmp_path / "cfg ok"
    repo.mkdir()
    (repo / ".dfs.toml").write_text(
        f"[tests]\ncommand = {toml_array(PYTEST_CMD)}\nresume = true\nrun_timeout_s = 45\n",
        encoding="utf-8",
        newline="\n",
    )
    cfg = load_config(repo)
    assert cfg.resume is True
    assert cfg.run_timeout_s == 45


def test_resume_real_pytest_runs_each_file_as_shard(
    tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = init_git_repo(tmp_path / "real pytest resume")
    tests = repo / "tests"
    tests.mkdir()
    (tests / "test_a.py").write_text("def test_a():\n    assert True\n", encoding="utf-8", newline="\n")
    (tests / "test_b.py").write_text("def test_b():\n    assert True\n", encoding="utf-8", newline="\n")
    (repo / ".gitignore").write_text(".pytest_cache/\n__pycache__/\n", encoding="utf-8", newline="\n")
    _write_cfg(repo, PYTEST_CMD, resume=True, timeout_s=0)
    _commit_all(repo)

    rc, out, err = run_cli_inproc(["-C", str(repo), "run"], capsys)
    assert rc == 0, out + err
    assert "== pytest shard tests/test_a.py ==" in out
    assert "== pytest shard tests/test_b.py ==" in out
    assert "verified: all @ tree " in out
    assert load_state(repo).tree_hash
    assert not progress_path(repo).exists()
