"""W1 tracked-ignored snapshot fix and historical receipt compatibility tests."""
from __future__ import annotations

import json
import os
import pathlib
import subprocess
import sys
import threading
import time

import pytest

from conftest import _isolated_git_env, git, write_dfs_toml
from test_go_interop import (
    _pytest_bin_dir, _strip_pythonpath, _write, assert_two_line_block, git_dir,
    go_binary, make_project, oracle_python, read_state, state_file, worktree_tree_hash,
)


def _cli(oracle: pathlib.Path, go_bin: pathlib.Path, cli: str, repo: pathlib.Path, *args: str):
    cmd = [str(oracle), "-m", "dfs_cli"] if cli == "py" else [str(go_bin)]
    env = _strip_pythonpath(_isolated_git_env())
    env["PATH"] = str(_pytest_bin_dir()) + os.pathsep + env.get("PATH", "")
    env["PYTHONDONTWRITEBYTECODE"] = "1"
    return subprocess.run(
        [*cmd, "-C", str(repo), *args], cwd=str(repo), env=env, capture_output=True,
        text=True, encoding="utf-8", errors="replace", check=False,
    )


def _w1_add_tracked_ignored(repo: pathlib.Path, name: str, committed: bool) -> None:
    _write(repo / name, "A\n")
    if committed:
        assert git(repo, "add", name).returncode == 0
        assert git(repo, "commit", "-m", f"chore: add {name}").returncode == 0
    excl = git_dir(repo) / "info" / "exclude"
    excl.parent.mkdir(parents=True, exist_ok=True)
    with excl.open("a", encoding="utf-8", newline="\n") as fh:
        fh.write(f"/{name}\n")
    if not committed:
        assert git(repo, "add", "-f", name).returncode == 0


def _w1_tree_has_blob(repo: pathlib.Path, tree: str, rel: str) -> bool:
    listed = git(repo, "rev-parse", f"{tree}:{rel}")
    if listed.returncode != 0:
        return False
    blob = git(repo, "hash-object", f"--path={rel}", str(repo / rel))
    assert blob.returncode == 0, blob.stderr
    return listed.stdout.strip() == blob.stdout.strip()


def _w1_mutate_and_release(
    repo: pathlib.Path, name: str, ready: pathlib.Path, release: pathlib.Path, outcome: list[BaseException]
) -> None:
    try:
        deadline = time.monotonic() + 25
        while not ready.exists() and time.monotonic() < deadline:
            time.sleep(0.02)
        assert ready.exists(), "sync probe never wrote ready marker"
        _write(repo / name, "B-mid-run\n")
    except BaseException as exc:
        outcome.append(exc)
    finally:
        release.write_text("go\n", encoding="utf-8")


def _w1_seed_sync_project(tmp_path: pathlib.Path, mode: str) -> tuple[pathlib.Path, pathlib.Path, pathlib.Path]:
    repo = make_project(tmp_path / f"repo-{mode}")
    probe = tmp_path / "w1_sync_probe.py"
    probe.write_text(
        "import pathlib, sys, time\n"
        "ready, release = pathlib.Path(sys.argv[1]), pathlib.Path(sys.argv[2])\n"
        "ready.write_text('ready\\n', encoding='utf-8')\n"
        "deadline = time.monotonic() + 30\n"
        "while not release.exists():\n"
        "    if time.monotonic() > deadline:\n"
        "        raise SystemExit(2)\n"
        "    time.sleep(0.02)\n"
        "print('w1 probe ok')\n",
        encoding="utf-8",
    )
    ready, release = tmp_path / "ready", tmp_path / "release"
    write_dfs_toml(
        repo, command=[sys.executable, str(probe), str(ready), str(release)], extra="run_timeout_s = 60"
    )
    assert git(repo, "add", ".dfs.toml").returncode == 0
    assert git(repo, "commit", "-m", "chore: configure sync probe").returncode == 0
    return repo, ready, release


@pytest.mark.parametrize("mode", ["committed-ignored", "staged-ignored"])
def test_go_tracked_ignored_mutation_blocks_run_and_stop(
    oracle_python: pathlib.Path, go_binary: pathlib.Path, tmp_path: pathlib.Path, mode: str
) -> None:
    repo, ready, release = _w1_seed_sync_project(tmp_path, mode)
    name = "committed_ignored.txt" if mode == "committed-ignored" else "staged_ignored.txt"
    _w1_add_tracked_ignored(repo, name, committed=(mode == "committed-ignored"))
    release.write_text("pre-released\n", encoding="utf-8")
    p = _cli(oracle_python, go_binary, "go", repo, "run")
    assert p.returncode == 0, (p.stdout, p.stderr)
    baseline_bytes = state_file(repo).read_bytes()
    assert _w1_tree_has_blob(repo, read_state(repo)["tree_hash"], name), "signed tree omitted path"
    ready.unlink()
    release.unlink()
    outcome: list[BaseException] = []
    worker = threading.Thread(target=_w1_mutate_and_release, args=(repo, name, ready, release, outcome))
    worker.start()
    p = _cli(oracle_python, go_binary, "go", repo, "run")
    worker.join(timeout=35)
    assert not worker.is_alive() and not outcome, (outcome, "worker failed")
    lines = assert_two_line_block(p.returncode, p.stdout, p.stderr)
    assert "worktree changed while tests were running" in lines[0]
    assert state_file(repo).read_bytes() == baseline_bytes
    _write(repo / name, "C-post-sign\n")
    p = _cli(oracle_python, go_binary, "go", repo, "check", "--mode", "stop")
    lines = assert_two_line_block(p.returncode, p.stdout, p.stderr)
    assert "does not match the last verified tree" in lines[0]


def test_go_historical_receipt_compatibility_by_tree_domain(
    oracle_python: pathlib.Path, go_binary: pathlib.Path, tmp_path: pathlib.Path
) -> None:
    unaffected = make_project(tmp_path / "unaffected")
    _write(unaffected / "notes.txt", "one\n")
    assert _cli(oracle_python, go_binary, "py", unaffected, "run").returncode == 0
    assert _cli(oracle_python, go_binary, "go", unaffected, "check", "--mode", "stop").returncode == 0
    _write(unaffected / "notes.txt", "two\n")
    assert _cli(oracle_python, go_binary, "go", unaffected, "run").returncode == 0
    assert _cli(oracle_python, go_binary, "py", unaffected, "check", "--mode", "stop").returncode == 0
    affected = make_project(tmp_path / "affected")
    _w1_add_tracked_ignored(affected, "cign.txt", committed=True)
    legacy_tree = worktree_tree_hash(affected)
    assert not _w1_tree_has_blob(affected, legacy_tree, "cign.txt"), "M0 fixture lacks omission"
    _write(affected / "cign.txt", "B\n")
    legacy_receipt = {"schema_version": "1", "tree_hash": legacy_tree, "target": "all",
                      "verified_at": "2026-12-23T00:00:00+00:00", "fail_count": 0, "acceptance_key": ""}
    _write(state_file(affected), json.dumps(legacy_receipt, indent=2) + "\n")
    p = _cli(oracle_python, go_binary, "go", affected, "check", "--mode", "stop")
    lines = assert_two_line_block(p.returncode, p.stdout, p.stderr)
    assert "does not match the last verified tree" in lines[0]
    assert _cli(oracle_python, go_binary, "go", affected, "run").returncode == 0
    assert _cli(oracle_python, go_binary, "go", affected, "check", "--mode", "stop").returncode == 0
    assert _cli(oracle_python, go_binary, "py", affected, "run").returncode == 0
    p = _cli(oracle_python, go_binary, "go", affected, "check", "--mode", "stop")
    assert "does not match the last verified tree" in assert_two_line_block(p.returncode, p.stdout, p.stderr)[0]
    assert _cli(oracle_python, go_binary, "go", affected, "run").returncode == 0
    assert _w1_tree_has_blob(affected, read_state(affected)["tree_hash"], "cign.txt")
    p = _cli(oracle_python, go_binary, "py", affected, "check", "--mode", "stop")
    assert_two_line_block(p.returncode, p.stdout, p.stderr)
