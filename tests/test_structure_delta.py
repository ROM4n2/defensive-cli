"""Regression tests for structure identities using actual committed Git trees."""
from __future__ import annotations

import json

import pytest

from conftest import git, run_cli_subproc


def _write(repo, rel, text):
    path = repo / rel
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(text.encode("utf-8"))


def _commit(repo):
    assert git(repo, "add", "-A").returncode == 0
    result = git(repo, "commit", "-m", "structure fixture")
    assert result.returncode == 0, result.stderr
    return git(repo, "rev-parse", "HEAD").stdout.strip()


def _delta(repo, base):
    return run_cli_subproc(["check", "--mode", "ci", "--only", "structure", "--structure-base", base], cwd=repo)


@pytest.fixture
def python_debt(git_repo):
    _write(git_repo, "data/repo_structure.json", json.dumps({"max_function_lines": 2, "allowed_func_len": 1}))
    _write(git_repo, "模块 old.py", "def old():\n    value = 1\n    return value\n")
    return git_repo, _commit(git_repo)


def test_line_shift_and_uncommitted_files_do_not_create_new_debt(python_debt):
    repo, base = python_debt
    _write(repo, "模块 old.py", "\n\n\ndef old():\n    value = 1\n    return value\n")
    _commit(repo)
    _write(repo, "untracked.py", "def incomplete():\n    pass\n")
    _write(repo, "模块 old.py", "def dirty():\n    pass\n")
    status = git(repo, "status", "--porcelain").stdout
    result = _delta(repo, base)
    assert result.returncode == 0, result.stderr
    assert "no new findings" in result.stdout
    assert git(repo, "status", "--porcelain").stdout == status


def test_fix_in_one_file_does_not_pay_for_regression_in_another(python_debt):
    repo, base = python_debt
    _write(repo, "模块 old.py", "def old():\n    return 1\n")
    _write(repo, "new.py", "def new():\n    value = 1\n    return value\n")
    _commit(repo)

    legacy = run_cli_subproc(["check", "--mode", "ci", "--only", "structure"], cwd=repo)
    assert legacy.returncode == 0, legacy.stderr
    delta = _delta(repo, base)
    assert delta.returncode == 1
    assert "[FUNC_LEN] new.py:1: new()" in delta.stderr
    assert "old.py" not in delta.stderr


def test_scoped_methods_are_not_interchangeable(git_repo):
    repo = git_repo
    _write(repo, "views.py", "class A:\n    def show(self):\n        pass\n")
    base = _commit(repo)
    _write(repo, "views.py", "class B:\n    def show(self):\n        pass\n")
    _commit(repo)
    result = _delta(repo, base)
    assert result.returncode == 1
    assert "[STUB] views.py:2: B.show()" in result.stderr


def test_new_edge_in_an_existing_cycle_is_not_grandfathered(git_repo):
    repo = git_repo
    _write(repo, "a.py", "import b\n")
    _write(repo, "b.py", "import c\n")
    _write(repo, "c.py", "import a\n")
    base = _commit(repo)
    _write(repo, "a.py", "import b\nimport c\n")
    _commit(repo)
    result = _delta(repo, base)
    assert result.returncode == 1
    assert "[CYCLE] a.py -> c.py" in result.stderr
    assert "[CYCLE] a.py -> b.py" not in result.stderr


def test_new_cycle_includes_edges_from_unchanged_files(git_repo):
    repo = git_repo
    _write(repo, "left.py", "import right\n")
    _write(repo, "right.py", "value = 1\n")
    base = _commit(repo)
    _write(repo, "right.py", "import left\n")
    _commit(repo)
    result = _delta(repo, base)
    assert result.returncode == 1
    assert "[CYCLE] left.py -> right.py" in result.stderr
    assert "[CYCLE] right.py -> left.py" in result.stderr


def test_wider_candidate_policy_cannot_hide_regression(python_debt):
    repo, base = python_debt
    _write(repo, "data/repo_structure.json", json.dumps({"max_function_lines": 1000, "allowed_func_len": 1000}))
    _write(repo, "new.py", "def new():\n    value = 1\n    return value\n")
    _commit(repo)
    result = _delta(repo, base)
    assert result.returncode == 1
    assert "uses the base policy" in result.stdout
    assert "[FUNC_LEN] new.py:1: new()" in result.stderr


def test_missing_base_or_unparseable_commit_does_not_pass(git_repo):
    repo = git_repo
    base = git(repo, "rev-parse", "HEAD").stdout.strip()
    missing = _delta(repo, "history-not-fetched")
    assert missing.returncode == 1 and "cannot resolve Git revision" in missing.stderr
    _write(repo, "broken.py", "def (\n")
    _commit(repo)
    invalid = _delta(repo, base)
    assert invalid.returncode == 1 and "broken.py:1" in invalid.stderr
    assert "cannot compare unparsed Python" in invalid.stderr


def test_diverged_base_requires_merge_base(git_repo):
    repo = git_repo
    assert git(repo, "switch", "-c", "other").returncode == 0
    _write(repo, "base.txt", "other branch\n")
    unrelated = _commit(repo)
    assert git(repo, "switch", "main").returncode == 0
    result = _delta(repo, unrelated)
    assert result.returncode == 1 and "ancestor of HEAD" in result.stderr


@pytest.mark.parametrize("args", [[], ["--mode", "ci", "--only", "leak"], ["--mode", "ci", "--emit-baseline"]])
def test_structure_base_not_silently_ignored(git_repo, args):
    result = run_cli_subproc(["check", *args, "--structure-base", "HEAD"], cwd=git_repo)
    assert result.returncode == 1
    assert "--structure-base requires --mode ci" in result.stderr


def test_full_audit_prunes_only_ignored_untracked_root_dfs(git_repo):
    repo = git_repo
    base = git(repo, "rev-parse", "HEAD").stdout.strip()
    (repo / ".git/info/exclude").write_text("/.dfs/\n/ignored.py\n/nested/.dfs/\n", encoding="utf-8")
    bad = "def too_long():\n" + "    value = 1\n" * 65 + "    return value\n"
    full = ["check", "--mode", "ci", "--only", "structure"]
    baseline = run_cli_subproc(full, cwd=repo)
    _write(repo, ".dfs/private.py", bad)
    isolated = run_cli_subproc(full, cwd=repo)
    assert baseline.returncode == isolated.returncode == 0, isolated.stderr
    assert (baseline.stdout, baseline.stderr) == (isolated.stdout, isolated.stderr)

    _write(repo, "ignored.py", bad)
    _write(repo, "nested/.dfs/source.py", bad)
    result = run_cli_subproc(full, cwd=repo)
    assert result.returncode == 1
    assert "[FUNC_LEN] ignored.py:" in result.stderr
    assert "[FUNC_LEN] nested/.dfs/source.py:" in result.stderr
    assert ".dfs/private.py" not in result.stderr

    assert git(repo, "add", "-f", "--", ".dfs/private.py").returncode == 0
    result = run_cli_subproc(full, cwd=repo)
    assert result.returncode == 1
    assert "[FUNC_LEN] .dfs/private.py:" in result.stderr
    assert _delta(repo, base).returncode == 0
    assert git(repo, "commit", "-m", "tracked private path").returncode == 0
    committed = _delta(repo, base)
    assert committed.returncode == 1
    assert "[FUNC_LEN] .dfs/private.py:" in committed.stderr


def test_full_audit_does_not_prune_root_dfs_with_only_a_file_ignore(git_repo):
    repo = git_repo
    (repo / ".git/info/exclude").write_text("/.dfs/handoff.md\n", encoding="utf-8")
    _write(repo, ".dfs/source.py", "def incomplete():\n    pass\n")
    result = run_cli_subproc(["check", "--mode", "ci", "--only", "structure"], cwd=repo)
    assert result.returncode == 1
    assert "[STUB] .dfs/source.py:" in result.stderr
