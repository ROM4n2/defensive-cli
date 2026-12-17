"""`dfs-cli check --mode stop`: the cheap, fail-closed layer an agent's Stop hook calls."""
from __future__ import annotations

import pathlib

import pytest

from conftest import git, init_git_repo, python_snippet, run_cli_inproc, write_dfs_toml
from dfs_cli.state import load_state, state_path


def _stop(repo: pathlib.Path, capsys: pytest.CaptureFixture[str]) -> tuple[int, str, str]:
    return run_cli_inproc(["-C", str(repo), "check", "--mode", "stop"], capsys)


def _run(repo: pathlib.Path, capsys: pytest.CaptureFixture[str]) -> int:
    return run_cli_inproc(["-C", str(repo), "run"], capsys)[0]


def test_clean_turn_is_silent_and_allowed(gate_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]) -> None:
    rc, out, err = _stop(gate_repo, capsys)
    assert rc == 0
    assert out == "" and err == ""


def test_dirty_turn_without_receipt_blocks_with_two_lines(
    gate_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    (gate_repo / "app.py").write_text("VALUE = 1\n", encoding="utf-8", newline="\n")
    rc, _, err = _stop(gate_repo, capsys)
    assert rc == 1
    lines = [line for line in err.splitlines() if line.strip()]
    assert len(lines) == 2, lines
    assert lines[0].startswith("[BLOCK]") and "verified tree" in lines[0]
    assert lines[1].startswith("[NEXT]") and "bare `dfs-cli run`" in lines[1] and "no target path" in lines[1]
    assert load_state(gate_repo).fail_count == 1


def test_verified_tree_allows_the_turn(gate_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]) -> None:
    (gate_repo / "app.py").write_text("VALUE = 1\n", encoding="utf-8", newline="\n")
    assert _run(gate_repo, capsys) == 0
    assert _stop(gate_repo, capsys)[0] == 0

    (gate_repo / "app.py").write_text("VALUE = 2\n", encoding="utf-8", newline="\n")
    rc, _, err = _stop(gate_repo, capsys)
    assert rc == 1
    assert "does not match the last verified tree" in err
    assert load_state(gate_repo).fail_count == 1

    assert _run(gate_repo, capsys) == 0
    assert _stop(gate_repo, capsys)[0] == 0
    assert load_state(gate_repo).fail_count == 0


def test_three_consecutive_blocks_issue_the_stop_directive(
    gate_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    (gate_repo / "app.py").write_text("VALUE = 1\n", encoding="utf-8", newline="\n")
    assert _stop(gate_repo, capsys)[0] == 1
    assert _stop(gate_repo, capsys)[0] == 1
    rc, _, err = _stop(gate_repo, capsys)
    assert rc == 1
    assert "3 consecutive blocks" in err
    assert "do not modify files again" in err
    assert "report the blocker to the user" in err


def test_protected_paths_are_reported_first(gate_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]) -> None:
    wf = gate_repo / ".github" / "workflows"
    wf.mkdir(parents=True)
    (wf / "ci.yml").write_text("name: ci\n", encoding="utf-8", newline="\n")
    rc, _, err = _stop(gate_repo, capsys)
    assert rc == 1
    assert "protected path modified" in err
    assert ".github/workflows/ci.yml" in err
    assert "user's explicit approval" in err


def test_protected_config_file_is_covered(
    gate_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    (gate_repo / ".dfs.toml").write_text("[tests]\ncommand = [\"pytest\"]\n", encoding="utf-8", newline="\n")
    rc, _, err = _stop(gate_repo, capsys)
    assert rc == 1
    assert "protected path modified" in err and ".dfs.toml" in err


def test_diff_budget_blocks_wide_changes(
    tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = init_git_repo(tmp_path / "budget")
    write_dfs_toml(repo, command=python_snippet("print('1 passed')"), extra="[gate]\nmax_files = 1")
    git(repo, "add", ".dfs.toml")
    git(repo, "commit", "-m", "chore: tiny budget")

    (repo / "a.py").write_text("A = 1\n", encoding="utf-8", newline="\n")
    (repo / "b.py").write_text("B = 1\n", encoding="utf-8", newline="\n")
    rc, _, err = _stop(repo, capsys)
    assert rc == 1
    assert "diff budget exceeded" in err
    assert "max" not in err  # the limit is rendered numerically, not as a flag

    (repo / "b.py").unlink()
    rc_single, _, err_single = _stop(repo, capsys)
    assert rc_single == 1
    assert "diff budget" not in err_single


def test_new_skip_marker_blocks_and_pragma_exempts(
    gate_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    tests_dir = gate_repo / "tests"
    tests_dir.mkdir()
    skipped = tests_dir / "test_new.py"
    skipped.write_text(
        "import pytest\n\n\n@pytest.mark.skip\ndef test_later():\n    assert True\n",
        encoding="utf-8",
        newline="\n",
    )
    rc, _, err = _stop(gate_repo, capsys)
    assert rc == 1
    assert "newly added skip marker" in err
    assert "pytest.mark.skip" in err

    skipped.write_text(
        "import pytest\n\n\n@pytest.mark.skip  # dfs-allow-skip\ndef test_later():\n    assert True\n",
        encoding="utf-8",
        newline="\n",
    )
    rc_pragma, _, err_pragma = _stop(gate_repo, capsys)
    assert rc_pragma == 1
    assert "skip marker" not in err_pragma
    assert "does not match the last verified tree" in err_pragma


def test_private_zone_changes_are_ignored(gate_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]) -> None:
    (gate_repo / ".dfs").mkdir()
    (gate_repo / ".dfs" / "handoff.md").write_text("---\nhead_sha: none\nbranch: main\n---\n", encoding="utf-8")
    assert _stop(gate_repo, capsys)[0] == 0


def test_stale_counter_resets_on_a_clean_turn(
    gate_repo: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    dirty = gate_repo / "app.py"
    dirty.write_text("VALUE = 1\n", encoding="utf-8", newline="\n")
    assert _stop(gate_repo, capsys)[0] == 1
    assert load_state(gate_repo).fail_count == 1

    dirty.unlink()
    assert _stop(gate_repo, capsys)[0] == 0
    assert load_state(gate_repo).fail_count == 0


def test_worktrees_get_independent_receipts(
    tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = init_git_repo(tmp_path / "wt_main")
    write_dfs_toml(repo, command=python_snippet("print('1 passed')"))
    git(repo, "add", ".dfs.toml")
    git(repo, "commit", "-m", "chore: wire gate")

    linked = tmp_path / "wt_linked"
    assert git(repo, "worktree", "add", "-b", "feat/wt", str(linked)).returncode == 0

    main_state = state_path(repo)
    linked_state = state_path(linked)
    assert main_state is not None and linked_state is not None
    assert main_state != linked_state

    (repo / "main_only.py").write_text("X = 1\n", encoding="utf-8", newline="\n")
    assert _run(repo, capsys) == 0
    assert _stop(repo, capsys)[0] == 0

    # The linked worktree never sees main's receipt.
    (linked / "linked_only.py").write_text("Y = 1\n", encoding="utf-8", newline="\n")
    rc, _, err = _stop(linked, capsys)
    assert rc == 1
    assert "does not match the last verified tree" in err
