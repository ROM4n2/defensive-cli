"""`dfs-cli run`: locked template, path-only targets, empty-run rejection, tree-hash receipt."""
from __future__ import annotations

import json
import pathlib
import sys

import pytest

from conftest import git, init_git_repo, python_snippet, run_cli_inproc, write_dfs_toml
from dfs_cli.config import load_config
from dfs_cli.runner import _empty_run_reason, _plan
from dfs_cli.state import load_state, state_path


def _state(repo: pathlib.Path) -> dict:
    path = state_path(repo)
    assert path is not None and path.is_file()
    return json.loads(path.read_text(encoding="utf-8"))


def test_run_passes_and_writes_receipt_into_git_dir(
    gate_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    rc, out, err = run_cli_inproc(["-C", str(gate_repo), "run"], capsys)
    assert rc == 0, err
    assert "verified: all @ tree " in out, out
    assert "@ tree " in out

    state_file = state_path(gate_repo)
    assert state_file is not None
    assert state_file.parent == gate_repo / ".git"
    payload = _state(gate_repo)
    assert payload["fail_count"] == 0
    assert len(payload["tree_hash"]) == 40
    assert payload["verified_at"]


def test_run_appends_a_validated_path_target(
    gate_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    tests_dir = gate_repo / "tests"
    tests_dir.mkdir()
    (tests_dir / "test_sample.py").write_text("def test_ok():\n    assert True\n", encoding="utf-8", newline="\n")
    write_dfs_toml(gate_repo, command=python_snippet("import sys; print('ARG=' + sys.argv[1])"))

    rc, out, err = run_cli_inproc(["-C", str(gate_repo), "run", "tests/test_sample.py"], capsys)
    assert rc == 0, err
    assert "ARG=tests/test_sample.py" in out
    assert "targeted pass (no stop-gate receipt): tests/test_sample.py @ tree" in out
    assert "verified:" not in out
    assert "[NEXT]" in out and "bare `dfs-cli run`" in out


@pytest.mark.parametrize(
    "target",
    ["tests; rm -rf /", "..", "../outside", "tests/dir|cat", "--capture=no", "missing_dir/file.py"],
)
def test_run_rejects_non_path_targets(
    gate_repo: pathlib.Path, target: str, capsys: pytest.CaptureFixture[str]
) -> None:
    rc, _, err = run_cli_inproc(["-C", str(gate_repo), "run", target], capsys)
    assert rc == 1
    assert "[BLOCK]" in err and "[NEXT]" in err
    assert "verified:" not in err


def test_run_blocks_when_engine_fails(gate_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]) -> None:
    write_dfs_toml(gate_repo, command=python_snippet("import sys; print('boom'); sys.exit(1)"))
    rc, out, err = run_cli_inproc(["-C", str(gate_repo), "run"], capsys)
    assert rc == 1
    assert "boom" in out
    assert "exited 1" in err


def test_run_blocks_zero_test_case_green_run(gate_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]) -> None:
    write_dfs_toml(gate_repo, command=python_snippet("print('no tests ran in 0.01s')"))
    rc, _, err = run_cli_inproc(["-C", str(gate_repo), "run"], capsys)
    assert rc == 1
    assert "zero test cases executed" in err
    assert "not a pass" in err
    assert load_state(gate_repo).tree_hash == ""


def test_run_blocks_missing_engine(gate_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]) -> None:
    write_dfs_toml(gate_repo, command=["definitely-not-a-real-engine-xyz"])
    rc, _, err = run_cli_inproc(["-C", str(gate_repo), "run"], capsys)
    assert rc == 1
    assert "not on PATH" in err


def test_run_blocks_on_invalid_toml(gate_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]) -> None:
    (gate_repo / ".dfs.toml").write_text("[tests\ncommand = 1\n", encoding="utf-8")
    rc, _, err = run_cli_inproc(["-C", str(gate_repo), "run"], capsys)
    assert rc == 1
    assert "not valid TOML" in err


def test_run_without_git_repository_fails_closed(tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]) -> None:
    plain = tmp_path / "plain"
    plain.mkdir()
    write_dfs_toml(plain, command=python_snippet("print('1 passed')"))
    rc, _, err = run_cli_inproc(["-C", str(plain), "run"], capsys)
    assert rc == 1
    assert "tree hash" in err


@pytest.mark.parametrize(
    "engine,output,expected",
    [
        ("pytest", "no tests ran in 0.01s", True),
        ("pytest", "1 passed in 0.02s", False),
        ("pytest", "2 skipped in 0.01s", True),
        ("go", "?   pkg [no test files]", True),
        ("go", "ok  pkg 0.01s", False),
        ("go", "FAIL\tpkg [build failed]\n?   \tpkg2 [no test files]", False),
        ("node", "0 passing (2ms)", True),
        ("python", "1 passed", False),
        ("pwsh", "ok  \tpkg\t0.01s\n?   \tpkg2\t[no test files]\n", False),
        ("pwsh", "?   \tpkg [no test files]", True),
    ],
)
def test_empty_run_heuristics(engine: str, output: str, expected: bool) -> None:
    assert (_empty_run_reason(engine, output) is not None) is expected


def test_run_detects_real_pytest_with_no_tests(
    tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = init_git_repo(tmp_path / "no_tests")
    write_dfs_toml(repo, command=[sys.executable, "-m", "pytest", "-q"])
    (repo / "module.py").write_text("VALUE = 1\n", encoding="utf-8", newline="\n")
    git(repo, "add", ".dfs.toml", "module.py")
    git(repo, "commit", "-m", "chore: no tests yet")

    rc, _, err = run_cli_inproc(["-C", str(repo), "run"], capsys)
    assert rc == 1
    assert "zero test cases executed" in err or "exited 5" in err


@pytest.mark.parametrize("with_receipt", [False, True])
def test_run_rejects_a_tree_changed_by_a_passing_test(
    gate_repo: pathlib.Path, capsys: pytest.CaptureFixture[str], with_receipt: bool
) -> None:
    source = gate_repo / "app.py"
    source.write_bytes(b"VALUE = 1\n")
    write_dfs_toml(gate_repo, command=python_snippet(
        "from pathlib import Path\n"
        "if Path('.git/change-during-test').exists():\n"
        "    Path('app.py').write_bytes(b'VALUE = 2\\n')\n"
        "print('1 passed')"
    ))
    assert git(gate_repo, "add", "app.py", ".dfs.toml").returncode == 0
    assert git(gate_repo, "commit", "-m", "wire a test that may mutate the worktree").returncode == 0

    command = ["-C", str(gate_repo), "run"]
    receipt = state_path(gate_repo)
    assert receipt is not None
    if with_receipt:
        assert run_cli_inproc(command, capsys)[0] == 0
    before = receipt.read_bytes() if with_receipt else None
    (gate_repo / ".git" / "change-during-test").touch()

    rc, out, err = run_cli_inproc(command, capsys)
    assert source.read_bytes() == b"VALUE = 2\n"
    assert rc == 1, (out, err)
    assert "1 passed" in out and "verified:" not in out
    assert "worktree changed while tests were running" in err
    assert "[NEXT]" in err
    if with_receipt:
        assert receipt.read_bytes() == before
    else:
        assert not receipt.exists()


def _init_go_repo(tmp_path: pathlib.Path, *, command: list[str] | None = None) -> pathlib.Path:
    repo = init_git_repo(tmp_path / "go_repo")
    (repo / "go.mod").write_text("module example.com/demo\n\ngo 1.22\n", encoding="utf-8", newline="\n")
    (repo / "main_test.go").write_text("package demo\n", encoding="utf-8", newline="\n")
    mem = repo / "internal" / "memory"
    mem.mkdir(parents=True)
    (mem / "store_test.go").write_text("package memory\n", encoding="utf-8", newline="\n")
    if command is not None:
        write_dfs_toml(repo, command=command)
        git(repo, "add", ".dfs.toml")
    git(repo, "add", "go.mod", "main_test.go", "internal/memory/store_test.go")
    git(repo, "commit", "-m", "chore: seed go repo")
    return repo


def _init_go_modules_repo(tmp_path: pathlib.Path) -> pathlib.Path:
    repo = _init_go_repo(tmp_path)
    desktop = repo / "desktop"
    bridge = desktop / "bridge"
    bridge.mkdir(parents=True)
    (desktop / "go.mod").write_text(
        "module example.com/demo/desktop\n\ngo 1.22\n\n"
        "require example.com/demo v0.0.0\n\nreplace example.com/demo => ..\n",
        encoding="utf-8",
        newline="\n",
    )
    (bridge / "bridge_test.go").write_text("package bridge\n", encoding="utf-8", newline="\n")
    git(repo, "add", "desktop")
    git(repo, "commit", "-m", "chore: add nested go module")
    return repo


@pytest.mark.parametrize(
    "raw_target,expected_arg",
    [
        ("internal/memory", "./internal/memory"),
        ("./internal/memory", "./internal/memory"),
        (r".\internal\memory\\", "./internal/memory"),
        ("internal/memory/...", "./internal/memory/..."),
        ("./internal/memory/...", "./internal/memory/..."),
        (r".\internal\memory\...", "./internal/memory/..."),
        (".", "."),
        ("./", "."),
        (r".\\", "."),
        ("./...", "./..."),
        ("...", "./..."),
        (r".\...", "./..."),
        ("internal/memory/store_test.go", "./internal/memory"),
        (r".\internal\memory\store_test.go", "./internal/memory"),
        ("main_test.go", "."),
    ],
)
def test_go_plan_replaces_wildcard_and_normalizes_targets(
    tmp_path: pathlib.Path, raw_target: str, expected_arg: str
) -> None:
    repo = _init_go_repo(tmp_path)
    cfg = load_config(repo)
    argv, label, _full = _plan(cfg, repo, raw_target)
    assert argv == ["go", "test", expected_arg]
    assert label == expected_arg


@pytest.mark.parametrize(
    "command,expected_argv",
    [
        (["go", "test", "-race", "-count=1", "./..."], ["go", "test", "-race", "-count=1", "./internal/memory"]),
        (["go", "test", "-v", "./...", "-run", "TestStore"], ["go", "test", "-v", "./internal/memory", "-run", "TestStore"]),
        (["go", "test", "-race"], ["go", "test", "-race", "./internal/memory"]),
    ],
)
def test_go_plan_preserves_extra_flags(
    tmp_path: pathlib.Path, command: list[str], expected_argv: list[str]
) -> None:
    repo = _init_go_repo(tmp_path, command=command)
    cfg = load_config(repo)
    argv, label, _full = _plan(cfg, repo, "internal/memory")
    assert argv == expected_argv
    assert label == "./internal/memory"


@pytest.mark.parametrize(
    "bad_target",
    [
        "..",
        "../outside",
        "../outside/...",
        "internal/../../outside",
        "internal/memory/../../../...",
        "/...",
        "/",
        "main_test.go/...",
        "missing/pkg",
        "missing/pkg/...",
    ],
)
def test_go_rejects_escaping_or_invalid_targets(
    tmp_path: pathlib.Path, bad_target: str, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = _init_go_repo(tmp_path)
    rc, _, err = run_cli_inproc(["-C", str(repo), "run", bad_target], capsys)
    assert rc == 1
    assert "[BLOCK]" in err and "[NEXT]" in err


def test_go_targeted_no_test_files_guard_still_blocks(
    tmp_path: pathlib.Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    import subprocess
    from dfs_cli import runner

    repo = _init_go_repo(tmp_path)
    empty = repo / "internal" / "empty"
    empty.mkdir()
    (empty / "empty.go").write_text("package empty\n", encoding="utf-8", newline="\n")

    seen: list[list[str]] = []

    def fake_spawn(argv: list[str], root: pathlib.Path) -> subprocess.CompletedProcess[str]:
        seen.append(argv)
        return subprocess.CompletedProcess(argv, 0, "?   \texample.com/demo/internal/empty\t[no test files]\n", "")

    monkeypatch.setattr(runner, "_spawn", fake_spawn)
    rc, _, err = run_cli_inproc(["-C", str(repo), "run", "internal/empty"], capsys)
    assert seen == [["go", "test", "./internal/empty"]]
    assert rc == 1
    assert "go test found no test files" in err
    assert load_state(repo).tree_hash == ""


def test_targeted_run_neither_creates_nor_overwrites_full_suite_receipt(
    gate_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    tests_dir = gate_repo / "tests"
    tests_dir.mkdir()
    (tests_dir / "test_sample.py").write_text("def test_ok():\n    assert True\n", encoding="utf-8", newline="\n")

    rc, _, err = run_cli_inproc(["-C", str(gate_repo), "run", "tests/test_sample.py"], capsys)
    assert rc == 0, err
    receipt = state_path(gate_repo)
    assert receipt is not None and not receipt.exists()
    assert run_cli_inproc(["-C", str(gate_repo), "check", "--mode", "stop"], capsys)[0] == 1

    assert run_cli_inproc(["-C", str(gate_repo), "run"], capsys)[0] == 0
    full_bytes = receipt.read_bytes()
    assert load_state(gate_repo).target == "all"
    assert run_cli_inproc(["-C", str(gate_repo), "check", "--mode", "stop"], capsys)[0] == 0

    assert run_cli_inproc(["-C", str(gate_repo), "run", "tests/test_sample.py"], capsys)[0] == 0
    assert receipt.read_bytes() == full_bytes
    assert run_cli_inproc(["-C", str(gate_repo), "check", "--mode", "stop"], capsys)[0] == 0


def test_go_wildcard_full_suite_target_writes_receipt_and_satisfies_stop(
    tmp_path: pathlib.Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    import subprocess
    from dfs_cli import runner

    repo = _init_go_repo(tmp_path)
    (repo / "dirty.txt").write_text("change\n", encoding="utf-8", newline="\n")
    seen: list[list[str]] = []

    def fake_spawn(argv: list[str], root: pathlib.Path) -> subprocess.CompletedProcess[str]:
        seen.append(argv)
        return subprocess.CompletedProcess(argv, 0, "ok  \texample.com/demo/internal/memory\t0.01s\n", "")

    monkeypatch.setattr(runner, "_spawn", fake_spawn)
    rc, out, err = run_cli_inproc(["-C", str(repo), "run", "..."], capsys)
    assert rc == 0, err
    assert "verified: ./... @ tree " in out
    assert seen == [["go", "test", "./..."]]
    assert load_state(repo).target == "./..."
    assert run_cli_inproc(["-C", str(repo), "check", "--mode", "stop"], capsys)[0] == 0


def test_go_targeted_nested_module_runs_in_module_dir(
    tmp_path: pathlib.Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    import subprocess
    from dfs_cli import runner

    repo = _init_go_modules_repo(tmp_path)
    seen: list[list[str]] = []

    def fake_spawn(argv: list[str], root: pathlib.Path) -> subprocess.CompletedProcess[str]:
        seen.append(argv)
        return subprocess.CompletedProcess(argv, 0, "ok  \texample.com/demo/desktop/bridge\t0.01s\n", "")

    monkeypatch.setattr(runner, "_spawn", fake_spawn)
    rc, out, err = run_cli_inproc(["-C", str(repo), "run", "./desktop/bridge"], capsys)
    assert rc == 0, err
    assert seen == [["go", "-C", "desktop", "test", "./bridge"]]
    assert "targeted pass (no stop-gate receipt): ./desktop/bridge @ tree " in out
    assert load_state(repo).tree_hash == ""


def test_go_nested_wildcard_target_does_not_claim_full_receipt(
    tmp_path: pathlib.Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    import subprocess
    from dfs_cli import runner

    repo = _init_go_modules_repo(tmp_path)
    seen: list[list[str]] = []

    def fake_spawn(argv: list[str], root: pathlib.Path) -> subprocess.CompletedProcess[str]:
        seen.append(argv)
        return subprocess.CompletedProcess(argv, 0, "ok  \texample.com/demo/desktop/bridge\t0.01s\n", "")

    monkeypatch.setattr(runner, "_spawn", fake_spawn)
    rc, out, err = run_cli_inproc(["-C", str(repo), "run", "desktop/..."], capsys)
    assert rc == 0, err
    assert seen == [["go", "-C", "desktop", "test", "./..."]]
    assert "targeted pass (no stop-gate receipt): ./desktop/... @ tree " in out
    assert load_state(repo).tree_hash == ""


def test_run_dash_c_subdir_resolves_target_relative_to_that_directory(
    tmp_path: pathlib.Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    import subprocess
    from dfs_cli import runner

    repo = _init_go_modules_repo(tmp_path)
    seen: list[list[str]] = []

    def fake_spawn(argv: list[str], root: pathlib.Path) -> subprocess.CompletedProcess[str]:
        seen.append(argv)
        return subprocess.CompletedProcess(argv, 0, "ok  \texample.com/demo/desktop/bridge\t0.01s\n", "")

    monkeypatch.setattr(runner, "_spawn", fake_spawn)
    rc, out, err = run_cli_inproc(["-C", str(repo / "desktop"), "run", "./bridge"], capsys)
    assert rc == 0, err
    assert seen == [["go", "-C", "desktop", "test", "./bridge"]]
    assert "targeted pass (no stop-gate receipt): ./desktop/bridge @ tree " in out


def test_go_bare_run_expands_nested_modules(
    tmp_path: pathlib.Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    import subprocess
    from dfs_cli import runner

    repo = _init_go_modules_repo(tmp_path)
    seen: list[list[str]] = []

    def fake_spawn(argv: list[str], root: pathlib.Path) -> subprocess.CompletedProcess[str]:
        seen.append(argv)
        if "-C" in argv:
            return subprocess.CompletedProcess(argv, 0, "ok  \texample.com/demo/desktop/bridge\t0.01s\n", "")
        return subprocess.CompletedProcess(argv, 0, "ok  \texample.com/demo/internal/memory\t0.01s\n", "")

    monkeypatch.setattr(runner, "_spawn", fake_spawn)
    rc, out, err = run_cli_inproc(["-C", str(repo), "run"], capsys)
    assert rc == 0, err
    assert seen == [["go", "test", "./..."], ["go", "-C", "desktop", "test", "./..."]]
    assert "== go module desktop ==" in out
    assert "verified: all @ tree " in out
    assert load_state(repo).target == "all"


def test_go_bare_run_blocks_and_names_failing_nested_module(
    tmp_path: pathlib.Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    import subprocess
    from dfs_cli import runner

    repo = _init_go_modules_repo(tmp_path)

    def fake_spawn(argv: list[str], root: pathlib.Path) -> subprocess.CompletedProcess[str]:
        if "-C" in argv:
            return subprocess.CompletedProcess(argv, 1, "FAIL\texample.com/demo/desktop/bridge [build failed]\n", "")
        return subprocess.CompletedProcess(argv, 0, "ok  \texample.com/demo/internal/memory\t0.01s\n", "")

    monkeypatch.setattr(runner, "_spawn", fake_spawn)
    rc, out, err = run_cli_inproc(["-C", str(repo), "run"], capsys)
    assert rc == 1
    assert "[BLOCK] run: go test failed in module(s): desktop (exit 1)." in err
    assert "[NEXT]" in err
    assert "verified:" not in out
    assert load_state(repo).tree_hash == ""


def test_go_module_discovery_skips_vendor_and_testdata(tmp_path: pathlib.Path) -> None:
    from dfs_cli.runner import _go_module_dirs

    repo = _init_go_modules_repo(tmp_path)
    for rel in ("vendor/x", "testdata/fixture", "node_modules/pkg", "desktop/vendor/y", ".hidden/z"):
        directory = repo / rel
        directory.mkdir(parents=True)
        (directory / "go.mod").write_text("module example.com/ignored\n", encoding="utf-8", newline="\n")
    assert [path.relative_to(repo).as_posix() for path in _go_module_dirs(repo)] == [".", "desktop"]


def test_config_rejects_unknown_top_level_section_with_tests_hint(
    gate_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    (gate_repo / ".dfs.toml").write_text('[run]\ncommand = ["pytest", "-q"]\n', encoding="utf-8", newline="\n")
    rc, _, err = run_cli_inproc(["-C", str(gate_repo), "run"], capsys)
    assert rc == 1
    assert "unknown section" in err.lower()
    assert "[run]" in err and "[tests]" in err


@pytest.mark.parametrize(
    "toml_body,bad_key",
    [
        ('[tests]\ncmd = ["pytest"]\n', "cmd"),
        ("[gate]\nmax_file = 5\n", "max_file"),
        ('[leak]\npatterns = ["foo"]\n', "patterns"),
        ("[unknown_table]\nfoo = 1\n", "unknown_table"),
    ],
)
def test_config_rejects_unknown_sections_and_keys(
    gate_repo: pathlib.Path, toml_body: str, bad_key: str, capsys: pytest.CaptureFixture[str]
) -> None:
    (gate_repo / ".dfs.toml").write_text(toml_body, encoding="utf-8", newline="\n")
    rc, _, err = run_cli_inproc(["-C", str(gate_repo), "run"], capsys)
    assert rc == 1
    assert bad_key in err


def test_run_src_layout_auto_adds_src_to_pythonpath(
    tmp_path: pathlib.Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = init_git_repo(tmp_path / "src_layout")
    pkg = repo / "src" / "demo_auto_pkg"
    pkg.mkdir(parents=True)
    (pkg / "__init__.py").write_text("ANSWER = 42\n", encoding="utf-8", newline="\n")
    tests_dir = repo / "tests"
    tests_dir.mkdir()
    (tests_dir / "test_demo.py").write_text(
        "from demo_auto_pkg import ANSWER\n\n\ndef test_answer():\n    assert ANSWER == 42\n",
        encoding="utf-8",
        newline="\n",
    )
    (repo / ".gitignore").write_text("__pycache__/\n", encoding="utf-8", newline="\n")
    write_dfs_toml(repo, command=[sys.executable, "-m", "pytest", "-q", "-p", "no:cacheprovider"])
    git(repo, "add", ".gitignore", "src/demo_auto_pkg/__init__.py", "tests/test_demo.py", ".dfs.toml")
    git(repo, "commit", "-m", "chore: seed src layout repo")

    monkeypatch.delenv("PYTHONPATH", raising=False)
    rc, out, err = run_cli_inproc(["-C", str(repo), "run"], capsys)
    assert rc == 0, out + err
    assert "1 passed" in out


def test_spawn_env_respects_existing_pythonpath_and_non_pytest(
    tmp_path: pathlib.Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    import os
    from dfs_cli.runner import _spawn_env

    repo = tmp_path / "env_repo"
    (repo / "src").mkdir(parents=True)
    src_str = str((repo / "src").resolve())

    monkeypatch.delenv("PYTHONPATH", raising=False)
    assert _spawn_env(["go", "test", "./..."], repo) is None
    env_clean = _spawn_env(["pytest", "-q"], repo)
    assert env_clean is not None and env_clean["PYTHONPATH"] == src_str

    monkeypatch.setenv("PYTHONPATH", "/custom/override")
    env_existing = _spawn_env(["pytest", "-q"], repo)
    assert env_existing is not None
    assert env_existing["PYTHONPATH"] == f"/custom/override{os.pathsep}{src_str}"

    monkeypatch.setenv("PYTHONPATH", src_str)
    env_unchanged_path = _spawn_env(["pytest", "-q"], repo)
    assert env_unchanged_path is not None
    assert env_unchanged_path["PYTHONPATH"] == src_str
    assert env_unchanged_path["PYTHONDONTWRITEBYTECODE"] == "1"

    monkeypatch.setenv("PYTHONPATH", "src")
    env_unchanged_path = _spawn_env(["pytest", "-q"], repo)
    assert env_unchanged_path is not None
    assert env_unchanged_path["PYTHONPATH"] == "src"
    assert env_unchanged_path["PYTHONDONTWRITEBYTECODE"] == "1"


def test_run_closes_child_stdin_to_prevent_interactive_hang(gate_repo: pathlib.Path) -> None:
    import os
    import subprocess

    write_dfs_toml(
        gate_repo,
        command=python_snippet("import sys; data = sys.stdin.read(); print(f'1 passed len={len(data)}')"),
    )
    env = dict(os.environ)
    src_dir = str(pathlib.Path(__file__).resolve().parents[1] / "src")
    env["PYTHONPATH"] = f"{src_dir}{os.pathsep}{env['PYTHONPATH']}" if env.get("PYTHONPATH") else src_dir

    proc = subprocess.Popen(
        [sys.executable, "-m", "dfs_cli", "-C", str(gate_repo), "run"],
        stdin=subprocess.PIPE,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
        encoding="utf-8",
        errors="replace",
        env=env,
    )
    try:
        try:
            rc = proc.wait(timeout=15)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.communicate()
            pytest.fail("dfs-cli run hung waiting on inherited stdin instead of detaching child stdin")
        out = proc.stdout.read() if proc.stdout else ""
        err = proc.stderr.read() if proc.stderr else ""
    finally:
        for stream in (proc.stdin, proc.stdout, proc.stderr):
            if stream is not None and not stream.closed:
                stream.close()

    assert rc == 0, out + err
    assert "1 passed len=0" in out


def test_acceptance_with_required_stdin_fails_without_a_receipt(gate_repo: pathlib.Path) -> None:
    import os
    import subprocess

    command = python_snippet(
        "import sys; data = sys.stdin.read(); "
        "print('validated input' if data == 'fixture\\n' else 'required input missing'); "
        "sys.exit(0 if data == 'fixture\\n' else 3)"
    )
    write_dfs_toml(gate_repo, extra=f"[tests]\nacceptance_command = {json.dumps(command)}")
    src = pathlib.Path(__file__).resolve().parents[1] / "src"
    env = dict(os.environ)
    env["PYTHONPATH"] = os.pathsep.join(filter(None, (str(src), env.get("PYTHONPATH"))))

    proc = subprocess.run(
        [sys.executable, "-m", "dfs_cli", "-C", str(gate_repo), "run", "--acceptance"],
        input="fixture\n",
        capture_output=True,
        text=True,
        encoding="utf-8",
        env=env,
        timeout=15,
        check=False,
    )

    assert proc.returncode == 1, proc.stdout + proc.stderr
    assert "required input missing" in proc.stdout
    assert "exited 3" in proc.stderr
    assert "verified (repository)" not in proc.stdout
    assert not load_state(gate_repo).acceptance_key


def test_run_emits_live_progress_heartbeat_for_slow_engines(
    gate_repo: pathlib.Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    from dfs_cli import runner

    marker = gate_repo / ".git" / "engine-finished"
    write_dfs_toml(gate_repo, command=python_snippet(
        "import time\n"
        "from pathlib import Path\n"
        "print('slow-start', flush=True)\n"
        "time.sleep(0.35)\n"
        "Path('.git/engine-finished').write_text('done')\n"
        "print('1 passed')"
    ))
    original = runner._emit_progress
    ticks: list[tuple[float, bool]] = []

    def spy(argv: list[str], elapsed: float, **details: object) -> None:
        ticks.append((elapsed, marker.exists()))
        original(argv, elapsed, **details)

    monkeypatch.setattr(runner, "PROGRESS_INTERVAL_S", 0.05)
    monkeypatch.setattr(runner, "_emit_progress", spy)
    rc, out, err = run_cli_inproc(["-C", str(gate_repo), "run"], capsys)

    assert rc == 0, out + err
    assert any(not finished for _elapsed, finished in ticks)
    assert "[RUN]" in err and "still running" in err
    assert "slow-start" in out and "1 passed" in out
    assert "verified: all @ tree " in out
    assert load_state(gate_repo).tree_hash


def test_run_keeps_fast_engines_free_of_progress_noise(
    gate_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    rc, out, err = run_cli_inproc(["-C", str(gate_repo), "run"], capsys)
    assert rc == 0, out + err
    assert "[RUN]" not in err
    assert "1 passed" in out and "verified: all @ tree " in out


def test_run_captures_stdout_and_stderr_concurrently(
    gate_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    write_dfs_toml(gate_repo, command=python_snippet(
        "import sys\n"
        "print('engine stdout')\n"
        "print('engine stderr', file=sys.stderr)\n"
        "print('1 passed')"
    ))
    rc, out, err = run_cli_inproc(["-C", str(gate_repo), "run"], capsys)
    assert rc == 0, out + err
    assert "engine stdout" in out and "engine stderr" in out
    assert "verified: all @ tree " in out


def test_progress_label_stays_single_line_and_bounded() -> None:
    from dfs_cli.runner import _progress_label

    label = _progress_label(["python", "-c", "line one\nline two" + "x" * 200])
    assert "\n" not in label
    assert label.endswith("...")
    assert len(label) <= 80


def test_heartbeat_reports_last_output_for_stalled_engine(
    gate_repo: pathlib.Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    from dfs_cli import runner

    write_dfs_toml(gate_repo, command=python_snippet(
        "import time\n"
        "print('tests/test_hang.py::test_stuck', flush=True)\n"
        "time.sleep(0.4)\n"
        "print('1 passed')"
    ))
    monkeypatch.setattr(runner, "PROGRESS_INTERVAL_S", 0.05)
    rc, out, err = run_cli_inproc(["-C", str(gate_repo), "run"], capsys)

    assert rc == 0, out + err
    heartbeats = [line for line in err.splitlines() if line.startswith("[RUN]")]
    assert any(
        "last output" in line and "tests/test_hang.py::test_stuck" in line for line in heartbeats
    ), err
    assert "1 passed" in out and "verified: all @ tree " in out


def test_heartbeat_marks_engine_with_no_output_yet(
    gate_repo: pathlib.Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    from dfs_cli import runner

    write_dfs_toml(gate_repo, command=python_snippet(
        "import time\n"
        "time.sleep(0.3)\n"
        "print('1 passed')"
    ))
    monkeypatch.setattr(runner, "PROGRESS_INTERVAL_S", 0.05)
    rc, out, err = run_cli_inproc(["-C", str(gate_repo), "run"], capsys)

    assert rc == 0, out + err
    heartbeats = [line for line in err.splitlines() if line.startswith("[RUN]")]
    assert any("no output yet" in line for line in heartbeats), err


def test_heartbeat_surfaces_partial_output_without_trailing_newline(
    gate_repo: pathlib.Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    from dfs_cli import runner

    write_dfs_toml(gate_repo, command=python_snippet(
        "import sys, time\n"
        "sys.stdout.write('partial-progress...')\n"
        "sys.stdout.flush()\n"
        "time.sleep(0.4)\n"
        "print()\n"
        "print('1 passed')"
    ))
    monkeypatch.setattr(runner, "PROGRESS_INTERVAL_S", 0.05)
    rc, out, err = run_cli_inproc(["-C", str(gate_repo), "run"], capsys)

    assert rc == 0, out + err
    heartbeats = [line for line in err.splitlines() if line.startswith("[RUN]")]
    assert any("partial-progress" in line for line in heartbeats), err


def test_progress_excerpt_stays_single_line_and_bounded() -> None:
    from dfs_cli.runner import _progress_excerpt

    excerpt = _progress_excerpt("line one\nline two" + "x" * 200)
    assert "\n" not in excerpt
    assert excerpt.endswith("...")
    assert len(excerpt) <= 80


def test_run_captures_output_beyond_pipe_buffer_without_blocking(
    gate_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    write_dfs_toml(gate_repo, command=python_snippet(
        "for i in range(4000):\n"
        "    print(f'line-{i}')\n"
        "print('1 passed')"
    ))
    rc, out, err = run_cli_inproc(["-C", str(gate_repo), "run"], capsys)

    assert rc == 0, out + err
    assert "earlier line(s) omitted" in out
    assert "line-3998" in out
    assert "verified: all @ tree " in out
