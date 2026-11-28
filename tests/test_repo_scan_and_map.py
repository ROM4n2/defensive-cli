"""Tests for `dfs-cli repo scan` and `dfs-cli repo map-status`."""
from __future__ import annotations

import pathlib

import pytest

from conftest import git, init_git_repo, run_cli_inproc


def test_repo_scan_detects_vacuous_test_and_hardcoded_path(
    tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    empty_dir = tmp_path / "empty"
    empty_dir.mkdir()
    assert run_cli_inproc(["repo", "scan", "--scan-dir", str(empty_dir)], capsys)[0] == 2

    bad_dir = tmp_path / "bad"
    bad_dir.mkdir()
    host_p = "C:/" + "Users/bob/secret.txt"
    (bad_dir / "test_demo.py").write_text(
        f"def test_nothing():\n    pass\n\nP = '{host_p}'\n",
        encoding="utf-8",
    )
    rc, _, err = run_cli_inproc(["repo", "scan", "--scan-dir", str(bad_dir)], capsys)
    assert rc == 1
    assert "[VACUOUS_TEST]" in err
    assert "[HARDCODED_PATH]" in err

    good_dir = tmp_path / "good"
    good_dir.mkdir()
    (good_dir / "test_ok.py").write_text("def test_real():\n    assert 1 + 1 == 2\n", encoding="utf-8")
    assert run_cli_inproc(["repo", "scan", "--scan-dir", str(good_dir)], capsys)[0] == 0


def test_repo_map_status_fresh_vs_stale_and_missing(
    tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = init_git_repo(tmp_path / "map_repo")
    # Missing .dfs/repo-map.md -> exit 1
    assert run_cli_inproc(["repo", "map-status", "--target", str(repo)], capsys)[0] == 1

    sha0 = git(repo, "rev-parse", "HEAD").stdout.strip()
    (repo / ".dfs").mkdir()
    map_file = repo / ".dfs" / "repo-map.md"
    map_file.write_text(f"---\ngenerated_at_sha: {sha0}\n---\n# Map\n", encoding="utf-8")

    # Fresh at 0 commits behind -> exit 0
    rc, out, _ = run_cli_inproc(["repo", "map-status", "--target", str(repo), "--max-stale-commits", "2"], capsys)
    assert rc == 0 and "[FRESH]" in out

    # Add 3 commits -> stale beyond limit 2 -> exit 1
    for i in range(3):
        (repo / f"f{i}.txt").write_text(f"v{i}\n", encoding="utf-8")
        git(repo, "add", f"f{i}.txt")
        git(repo, "commit", "-m", f"feat: step {i}")
    rc_stale, _, err_stale = run_cli_inproc(
        ["repo", "map-status", "--target", str(repo), "--max-stale-commits", "2"],
        capsys,
    )
    assert rc_stale == 1 and "[STALE]" in err_stale

    # Missing header -> exit 1
    map_file.write_text("# No frontmatter\n", encoding="utf-8")
    assert run_cli_inproc(["repo", "map-status", "--target", str(repo)], capsys)[0] == 1

    # Non-git dir -> exit 2
    plain = tmp_path / "not_a_repo"
    plain.mkdir()
    assert run_cli_inproc(["repo", "map-status", "--target", str(plain)], capsys)[0] == 2
