"""`dfs-cli run`: locked template, path-only targets, empty-run rejection, tree-hash receipt."""
from __future__ import annotations

import json
import pathlib
import sys

import pytest

from conftest import git, init_git_repo, python_snippet, run_cli_inproc, write_dfs_toml
from dfs_cli.runner import _empty_run_reason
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
    assert "verified: tests/test_sample.py @ tree" in out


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
        ("node", "0 passing (2ms)", True),
        ("python", "1 passed", False),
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
