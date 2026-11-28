"""Tests for `dfs-cli ship ddl-lint`, `dfs-cli ship changelog`, and `dfs-cli bench`."""
from __future__ import annotations

import pathlib

import pytest

from conftest import git, init_git_repo, run_cli_inproc
from dfs_cli.bench.runner import detect_language


def test_ship_ddl_lint_safe_vs_dangerous_and_missing(
    tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    safe_sql = tmp_path / "safe.sql"
    safe_sql.write_text(
        "ALTER TABLE users ADD COLUMN nickname VARCHAR(64) NULL;\n"
        "CREATE INDEX CONCURRENTLY idx_users_nick ON users (nickname);\n",
        encoding="utf-8",
    )
    assert run_cli_inproc(["ship", "ddl-lint", str(safe_sql)], capsys)[0] == 0

    bad_sql = tmp_path / "bad.sql"
    bad_sql.write_text("ALTER TABLE users ADD COLUMN role TEXT NOT NULL;\n", encoding="utf-8")
    rc, _, err = run_cli_inproc(["ship", "ddl-lint", str(bad_sql)], capsys)
    assert rc == 1 and "ADD_COLUMN_NOT_NULL_NO_DEFAULT" in err

    assert run_cli_inproc(["ship", "ddl-lint", str(tmp_path / "missing.sql")], capsys)[0] == 2


def test_ship_changelog_dry_run_utf8_and_heading_insertion(
    tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = init_git_repo(tmp_path / "rel_repo")
    (repo / "CHANGELOG.md").write_text(
        "# Changelog\n\nCurated project header.\n\n## [v1.0.0] - 2026-01-01\n\n- Initial release\n",
        encoding="utf-8",
        newline="\n",
    )
    git(repo, "add", "CHANGELOG.md")
    git(repo, "commit", "-m", "chore: init changelog")
    git(repo, "tag", "-a", "v1.0.0", "-m", "v1.0.0")

    (repo / "a.txt").write_text("hello\n", encoding="utf-8")
    git(repo, "add", "a.txt")
    # Non-ASCII UTF-8 commit message (must decode cleanly on Windows)
    git(repo, "commit", "-m", "feat(core): add unicode support cafe\u0301")

    # Dry-run default does not modify CHANGELOG.md
    rc, out, _ = run_cli_inproc(["-C", str(repo), "ship", "changelog", "--version", "1.1.0"], capsys)
    assert rc == 0
    assert "## [v1.1.0]" in out
    assert "## [v1.1.0]" not in (repo / "CHANGELOG.md").read_text(encoding="utf-8")

    # --write inserts before ## [v1.0.0], keeping # Changelog header intact
    rc_w, _, _ = run_cli_inproc(["-C", str(repo), "ship", "changelog", "--version", "1.1.0", "--write"], capsys)
    assert rc_w == 0
    body = (repo / "CHANGELOG.md").read_text(encoding="utf-8")
    assert body.index("# Changelog") < body.index("## [v1.1.0]") < body.index("## [v1.0.0]")

    # Invalid semver -> exit 2
    assert run_cli_inproc(["-C", str(repo), "ship", "changelog", "--version", "bad"], capsys)[0] == 2


def test_bench_language_detection_and_unknown_stack(
    tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    py_dir = tmp_path / "pyproj"
    py_dir.mkdir()
    (py_dir / "pyproject.toml").write_text("[project]\nname='x'\n", encoding="utf-8")
    assert detect_language(py_dir) == "python"

    go_dir = tmp_path / "goproj"
    go_dir.mkdir()
    (go_dir / "go.mod").write_text("module example.com/x\n", encoding="utf-8")
    assert detect_language(go_dir) == "go"

    empty = tmp_path / "empty_proj"
    empty.mkdir()
    assert detect_language(empty) == "unknown"
    assert run_cli_inproc(["bench", "--dir", str(empty)], capsys)[0] == 2
