"""PR1 contract tests: Go candidate run/Stop interop against frozen v4.5.0 oracle.

Every scenario builds an independent repository and invokes the Python oracle or the
built Go candidate serially; Go and Python never write the same worktree state at the
same time. The oracle is loaded from an isolated environment (never the checkout src/).
"""
from __future__ import annotations

import hashlib
import json
import os
import pathlib
import re
import subprocess
import sys
import tarfile
import tempfile

import pytest

from conftest import _isolated_git_env, git, init_git_repo

ROOT = pathlib.Path(__file__).resolve().parents[1]
GO_DIR = ROOT / "go"
ORACLE_VERSION = "4.5.0"
ORACLE_WHEEL_SHA256 = "59200a83df37ce36d2647b41ddeef312118b62e55906e7c8ff265b346f3ec2fc"
STATE_NAME = "dfs-state.json"


# ---------------------------------------------------------------------------
# Fixtures and helpers
# ---------------------------------------------------------------------------


def _write(path: pathlib.Path, text: str) -> pathlib.Path:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(text, encoding="utf-8", newline="\n")
    return path


def _strip_pythonpath(env: dict[str, str]) -> dict[str, str]:
    env.pop("PYTHONPATH", None)
    env.pop("PYTEST_ADDOPTS", None)
    return env


def _verify_oracle(py: pathlib.Path) -> pathlib.Path:
    code = (
        "import importlib.metadata as m, pathlib, sys, dfs_cli\n"
        "print(m.version('dfs-cli'))\n"
        "print(pathlib.Path(dfs_cli.__file__).resolve())\n"
        "print(pathlib.Path(sys.prefix).resolve())\n"
    )
    proc = subprocess.run(
        [str(py), "-c", code],
        env=_strip_pythonpath(_isolated_git_env()),
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
        check=False,
    )
    assert proc.returncode == 0, proc.stderr
    lines = proc.stdout.splitlines()
    assert lines[0] == ORACLE_VERSION, f"oracle version is {lines[0]!r}, expected {ORACLE_VERSION}"
    module = pathlib.Path(lines[1]).resolve()
    prefix = pathlib.Path(lines[2]).resolve()
    assert prefix in module.parents, f"oracle module {module} is not isolated under {prefix}"
    assert ROOT / "src" not in module.parents, f"oracle leaked checkout src/: {module}"
    return py


def _build_oracle(tmp_path_factory: pytest.TempPathFactory) -> pathlib.Path:
    wheel = ROOT / ".dfs" / "oracle" / "wheel" / f"dfs_cli-{ORACLE_VERSION}-py3-none-any.whl"
    base = tmp_path_factory.mktemp("oracle")
    if not wheel.is_file():
        archive = base / "v4.5.0.tar"
        subprocess.run(
            ["git", "-C", str(ROOT), "archive", "--format=tar", "-o", str(archive), "v4.5.0"],
            check=True,
            capture_output=True,
        )
        src = base / "src"
        src.mkdir()
        with tarfile.open(archive) as handle:
            handle.extractall(src, filter="data")
        wheel_dir = base / "wheel"
        subprocess.run(
            ["uv", "build", "--wheel", "--out-dir", str(wheel_dir), str(src)],
            check=True,
            capture_output=True,
            text=True,
        )
        wheel = wheel_dir / f"dfs_cli-{ORACLE_VERSION}-py3-none-any.whl"
    venv = base / "venv"
    subprocess.run(["uv", "venv", str(venv)], check=True, capture_output=True, text=True)
    py = venv / ("Scripts/python.exe" if os.name == "nt" else "bin/python")
    subprocess.run(
        ["uv", "pip", "install", "--python", str(py), "--no-deps", str(wheel)],
        check=True,
        capture_output=True,
        text=True,
    )
    return py


@pytest.fixture(scope="session")
def oracle_python(tmp_path_factory: pytest.TempPathFactory) -> pathlib.Path:
    wheel = ROOT / ".dfs" / "oracle" / "wheel" / f"dfs_cli-{ORACLE_VERSION}-py3-none-any.whl"
    if wheel.is_file():
        assert hashlib.sha256(wheel.read_bytes()).hexdigest() == ORACLE_WHEEL_SHA256
    candidates: list[pathlib.Path] = []
    explicit = os.environ.get("DFS_ORACLE_PYTHON")
    if explicit:
        candidates.append(pathlib.Path(explicit))
    candidates.extend(
        [
            ROOT / ".dfs" / "oracle" / "venv" / "Scripts" / "python.exe",
            ROOT / ".dfs" / "oracle" / "venv" / "bin" / "python",
        ]
    )
    for candidate in candidates:
        if candidate.is_file():
            return _verify_oracle(candidate)
    return _verify_oracle(_build_oracle(tmp_path_factory))


@pytest.fixture(scope="session")
def go_binary(tmp_path_factory: pytest.TempPathFactory) -> pathlib.Path:
    out_dir = tmp_path_factory.mktemp("go-bin")
    exe = out_dir / ("dfs-cli.exe" if os.name == "nt" else "dfs-cli")
    env = os.environ.copy()
    env["CGO_ENABLED"] = "0"
    env.pop("GOOS", None)
    env.pop("GOARCH", None)
    proc = subprocess.run(
        ["go", "-C", str(GO_DIR), "build", "-o", str(exe), "./cmd/dfs-cli"],
        env=env,
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
        check=False,
    )
    assert proc.returncode == 0, f"go build failed:\n{proc.stdout}\n{proc.stderr}"
    assert exe.is_file()
    return exe


def _pytest_bin_dir() -> pathlib.Path:
    bindir = pathlib.Path(sys.executable).resolve().parent
    names = ("pytest.exe", "pytest") if os.name == "nt" else ("pytest",)
    if any((bindir / name).is_file() for name in names):
        return bindir
    for directory in os.environ.get("PATH", "").split(os.pathsep):
        if not directory:
            continue
        if any((pathlib.Path(directory) / name).is_file() for name in names):
            return pathlib.Path(directory)
    raise AssertionError("pytest console script is not available on PATH")


@pytest.fixture(scope="session")
def clis(oracle_python: pathlib.Path, go_binary: pathlib.Path) -> dict[str, list[str]]:
    return {
        "py": [str(oracle_python), "-m", "dfs_cli"],
        "go": [str(go_binary)],
    }


@pytest.fixture
def call(clis: dict[str, list[str]], tmp_path: pathlib.Path):
    env = _strip_pythonpath(_isolated_git_env())
    # Pin core.quotePath=false as a user-level Git setting for both CLIs so Unicode
    # paths exercise product logic rather than ambient global config differences.
    gitconfig = _write(tmp_path / ".test-gitconfig", "[core]\n\tquotePath = false\n")
    env["GIT_CONFIG_GLOBAL"] = str(gitconfig)
    env["PATH"] = str(_pytest_bin_dir()) + os.pathsep + env.get("PATH", "")
    env["PYTHONDONTWRITEBYTECODE"] = "1"

    def _call(kind: str, args: list[str], *, cwd: pathlib.Path | None = None, unset: tuple[str, ...] = ()):
        skipped = {name.upper() for name in unset}
        proc = subprocess.run(
            [*clis[kind], *args],
            cwd=str(cwd or tmp_path),
            env={k: v for k, v in env.items() if k.upper() not in skipped},
            capture_output=True,
            text=True,
            encoding="utf-8",
            errors="replace",
            check=False,
        )
        return proc.returncode, proc.stdout, proc.stderr

    return _call


def _marker_files(marker: str) -> tuple[dict[str, str], str]:
    if marker == "pytest.ini":
        return {"pytest.ini": "[pytest]\n"}, "tests"
    if marker == "pyproject.toml":
        return {"pyproject.toml": "[tool.pytest.ini_options]\n"}, "tests"
    if marker == "setup.py":
        return {"setup.py": "# setup marker\n"}, "tests"
    if marker == "tox.ini":
        return {"tox.ini": "[pytest]\n"}, "tests"
    if marker == "tests":
        return {}, "tests"
    if marker == "test":
        return {}, "test"
    raise AssertionError(marker)


def make_project(
    path: pathlib.Path,
    *,
    marker: str = "pytest.ini",
    body: str = "def test_ok():\n    assert True\n",
    extra: dict[str, str] | None = None,
) -> pathlib.Path:
    repo = init_git_repo(path)
    files, tests_dir = _marker_files(marker)
    for rel, text in files.items():
        _write(repo / rel, text)
    _write(repo / tests_dir / "test_sample.py", body)
    for rel, text in (extra or {}).items():
        _write(repo / rel, text)
    git(repo, "add", "-A")
    assert git(repo, "commit", "-m", "chore: seed pytest slice").returncode == 0
    return repo


def git_dir(repo: pathlib.Path) -> pathlib.Path:
    proc = git(repo, "rev-parse", "--path-format=absolute", "--git-dir")
    if proc.returncode != 0:
        proc = git(repo, "rev-parse", "--absolute-git-dir")
    assert proc.returncode == 0, proc.stderr
    return pathlib.Path(proc.stdout.strip())


def state_file(repo: pathlib.Path) -> pathlib.Path:
    return git_dir(repo) / STATE_NAME


def read_state(repo: pathlib.Path) -> dict:
    return json.loads(state_file(repo).read_text(encoding="utf-8"))


def worktree_tree_hash(repo: pathlib.Path) -> str:
    with tempfile.TemporaryDirectory(prefix="dfs-test-index-") as tmp:
        env = _isolated_git_env()
        env["GIT_INDEX_FILE"] = str(pathlib.Path(tmp) / "index")
        add = subprocess.run(
            ["git", "-C", str(repo), "add", "-A"], env=env, capture_output=True, text=True, check=False
        )
        assert add.returncode == 0, add.stderr
        written = subprocess.run(
            ["git", "-C", str(repo), "write-tree"],
            env=env,
            capture_output=True,
            text=True,
            check=False,
        )
        assert written.returncode == 0, written.stderr
        digest = written.stdout.strip()
        assert len(digest) == 40
        return digest


def block_lines(err: str) -> list[str]:
    return [line for line in err.splitlines() if line.strip()]


def assert_two_line_block(rc: int, out: str, err: str) -> list[str]:
    assert rc == 1, (rc, out, err)
    lines = block_lines(err)
    assert len(lines) == 2, lines
    assert lines[0].startswith("[BLOCK] "), lines
    assert lines[1].startswith("[NEXT] "), lines
    return lines


def _stop(repo: pathlib.Path, cli: str, call) -> tuple[int, str, str]:
    return call(cli, ["-C", str(repo), "check", "--mode", "stop"])


def _run(repo: pathlib.Path, cli: str, call, *extra: str) -> tuple[int, str, str]:
    return call(cli, ["-C", str(repo), "run", *extra])


# ---------------------------------------------------------------------------
# 1. Receipt issuance and invalidation; bidirectional run -> Stop matrix
# ---------------------------------------------------------------------------


@pytest.mark.parametrize(
    "writer,reader",
    [("py", "py"), ("go", "py"), ("py", "go"), ("go", "go")],
)
def test_run_stop_receipt_matrix(writer: str, reader: str, call, tmp_path: pathlib.Path) -> None:
    repo = make_project(tmp_path / f"repo-{writer}-{reader}")
    _write(repo / "app.py", "VALUE = 1\n")
    rc, out, err = _stop(repo, reader, call)
    lines = assert_two_line_block(rc, out, err)
    assert "does not match the last verified tree" in lines[0]
    assert "verified=none" in lines[0]
    assert "bare `dfs-cli run` (with no target path)" in lines[1]
    assert "(attempt 1/3)." in lines[1]
    assert read_state(repo)["fail_count"] == 1

    rc, out, err = _run(repo, writer, call)
    assert rc == 0, (out, err)
    tree = worktree_tree_hash(repo)
    assert f"verified: all @ tree {tree[:10]}" in out
    state = read_state(repo)
    assert list(state) == ["schema_version", "tree_hash", "target", "verified_at", "fail_count", "acceptance_key"]
    assert state["schema_version"] == "1"
    assert state["tree_hash"] == tree
    assert state["target"] == "all"
    assert state["fail_count"] == 0
    assert state["acceptance_key"] == ""
    assert re.match(r"^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\+00:00$", state["verified_at"])

    rc, out, err = _stop(repo, reader, call)
    assert (rc, out, err) == (0, "", "")

    _write(repo / "app.py", "VALUE = 2\n")
    rc, out, err = _stop(repo, reader, call)
    lines = assert_two_line_block(rc, out, err)
    assert f"verified={tree[:10]}" in lines[0] and "now=" in lines[0]
    assert read_state(repo)["fail_count"] == 1
    assert read_state(repo)["tree_hash"] == tree


def test_receipt_state_bytes_match_oracle_format(call, tmp_path: pathlib.Path) -> None:
    normalized: dict[str, str] = {}
    for cli in ("py", "go"):
        repo = make_project(tmp_path / f"state-{cli}")
        rc, out, err = _run(repo, cli, call)
        assert rc == 0, (out, err)
        raw = state_file(repo).read_bytes()
        assert raw.endswith(b"\n") and b"\r" not in raw and not raw.startswith(b"\xef\xbb\xbf")
        normalized[cli] = re.sub(
            r'"verified_at": "[^"]+"', '"verified_at": "<timestamp>"', raw.decode("utf-8")
        )
    assert normalized["go"] == normalized["py"]
    assert normalized["go"].splitlines()[0] == "{"
    assert [p.name for p in state_file(tmp_path / "state-go").parent.glob("*.tmp")] == []


# ---------------------------------------------------------------------------
# 2. Clean tree, protected paths, budget, skip markers, retry counter
# ---------------------------------------------------------------------------


@pytest.mark.parametrize("cli", ["py", "go"])
def test_clean_tree_is_silent_and_resets_counter(cli: str, call, tmp_path: pathlib.Path) -> None:
    repo = make_project(tmp_path / "repo")
    rc, out, err = _stop(repo, cli, call)
    assert (rc, out, err) == (0, "", "")
    assert not state_file(repo).exists()

    _write(repo / "dirty.py", "X = 1\n")
    assert _stop(repo, cli, call)[0] == 1
    assert read_state(repo)["fail_count"] == 1

    (repo / "dirty.py").unlink()
    rc, out, err = _stop(repo, cli, call)
    assert (rc, out, err) == (0, "", "")
    assert read_state(repo)["fail_count"] == 0


@pytest.mark.parametrize("cli", ["py", "go"])
def test_protected_paths_block_first(cli: str, call, tmp_path: pathlib.Path) -> None:
    repo = make_project(tmp_path / "repo")
    for rel in (".github/workflows/ci.yml", ".githooks/pre-commit"):
        target = _write(repo / rel, "x\n")
        rc, out, err = _stop(repo, cli, call)
        lines = assert_two_line_block(rc, out, err)
        assert lines[0] == f"[BLOCK] protected path modified: {rel}"
        assert "revert those paths" in lines[1] and "user's explicit approval" in lines[1]
        target.unlink()
    assert read_state(repo)["fail_count"] == 2


@pytest.mark.parametrize("cli", ["py", "go"])
def test_diff_budget_limits_and_boundary(cli: str, call, tmp_path: pathlib.Path) -> None:
    wide = make_project(tmp_path / "wide")
    for index in range(31):
        _write(wide / f"f{index:02d}.py", "X = 1\n")
    rc, out, err = _stop(wide, cli, call)
    lines = assert_two_line_block(rc, out, err)
    assert "diff budget exceeded: 31 file(s) / 31 line(s) (limit 30 / 900)" in lines[0]
    assert "split the work into a smaller step" in lines[1]

    tall = make_project(tmp_path / "tall")
    _write(tall / "big.py", "X = 1\n" * 901)
    rc, out, err = _stop(tall, cli, call)
    lines = assert_two_line_block(rc, out, err)
    assert "diff budget exceeded: 1 file(s) / 901 line(s) (limit 30 / 900)" in lines[0]

    boundary = make_project(tmp_path / "boundary")
    for index in range(29):
        _write(boundary / f"f{index:02d}.py", "X = 1\n")
    _write(boundary / "big.py", "X = 1\n" * 871)
    rc, out, err = _stop(boundary, cli, call)
    lines = assert_two_line_block(rc, out, err)
    assert "diff budget" not in lines[0]
    assert "does not match the last verified tree" in lines[0]


@pytest.mark.parametrize("cli", ["py", "go"])
def test_new_skip_marker_blocks_and_pragma_exempts(cli: str, call, tmp_path: pathlib.Path) -> None:
    repo = make_project(tmp_path / "repo")
    skipped = _write(
        repo / "tests" / "test_new.py",
        "import pytest\n\n\n@pytest.mark.skip\ndef test_later():\n    assert True\n",
    )
    rc, out, err = _stop(repo, cli, call)
    lines = assert_two_line_block(rc, out, err)
    assert lines[0] == "[BLOCK] newly added skip marker: tests/test_new.py:4: 'pytest.mark.skip'"
    assert "fix the test instead of skipping it" in lines[1]
    assert "dfs-allow-skip" in lines[1]

    _write(
        skipped,
        "import pytest\n\n\n@pytest.mark.skip  # dfs-allow-skip\ndef test_later():\n    assert True\n",
    )
    rc, out, err = _stop(repo, cli, call)
    lines = assert_two_line_block(rc, out, err)
    assert "skip marker" not in lines[0]
    assert "does not match the last verified tree" in lines[0]

    tracked = make_project(tmp_path / "tracked", body="def test_ok():\n    assert True\n")
    _write(
        tracked / "tests" / "test_sample.py",
        "import pytest\n\n\n@pytest.mark.skipif(True, reason='x')\ndef test_ok():\n    assert True\n",
    )
    rc, out, err = _stop(tracked, cli, call)
    lines = assert_two_line_block(rc, out, err)
    assert lines[0].startswith("[BLOCK] newly added skip marker: tests/test_sample.py:4:")
    assert "'pytest.mark.skip'" in lines[0]


@pytest.mark.parametrize("cli", ["py", "go"])
def test_consecutive_blocks_escalate_to_stop_directive(cli: str, call, tmp_path: pathlib.Path) -> None:
    repo = make_project(tmp_path / "repo")
    _write(repo / "dirty.py", "X = 1\n")
    for attempt in (1, 2):
        rc, out, err = _stop(repo, cli, call)
        lines = assert_two_line_block(rc, out, err)
        assert lines[1].endswith(f"(attempt {attempt}/3).")
    rc, out, err = _stop(repo, cli, call)
    lines = assert_two_line_block(rc, out, err)
    assert lines[0].endswith("— 3 consecutive blocks")
    assert lines[1] == "[NEXT] do not modify files again; stop and report the blocker to the user now."
    assert read_state(repo)["fail_count"] == 3


@pytest.mark.parametrize("writer,reader", [("py", "go"), ("go", "py")])
def test_failure_counter_is_shared_across_clis(
    writer: str, reader: str, call, tmp_path: pathlib.Path
) -> None:
    repo = make_project(tmp_path / f"counter-{writer}-{reader}")
    _write(repo / "dirty.py", "X = 1\n")
    for _ in range(2):
        assert _stop(repo, writer, call)[0] == 1
    assert read_state(repo)["fail_count"] == 2
    rc, out, err = _stop(repo, reader, call)
    lines = assert_two_line_block(rc, out, err)
    assert "— 3 consecutive blocks" in lines[0]
    assert lines[1] == "[NEXT] do not modify files again; stop and report the blocker to the user now."
    assert read_state(repo)["fail_count"] == 3
    (repo / "dirty.py").unlink()
    assert _stop(repo, writer, call) == (0, "", "")
    assert read_state(repo)["fail_count"] == 0


# ---------------------------------------------------------------------------
# 3. Failure, zero cases, and mid-run tree mutation never issue receipts
# ---------------------------------------------------------------------------


@pytest.mark.parametrize("cli", ["py", "go"])
def test_failed_and_empty_runs_never_issue_receipt(cli: str, call, tmp_path: pathlib.Path) -> None:
    failed = make_project(
        tmp_path / "failed",
        body="def test_bad():\n    print('needle')\n    assert False\n",
    )
    rc, out, err = _run(failed, cli, call)
    lines = assert_two_line_block(rc, out, err)
    assert lines[0] == "[BLOCK] run: `pytest -q` exited 1."
    assert lines[1] == "[NEXT] fix the failure above, then re-run `dfs-cli run`."
    assert "needle" in out
    assert "verified:" not in out
    assert not state_file(failed).exists()

    empty = make_project(tmp_path / "empty", body="# no tests here\n")
    rc, out, err = _run(empty, cli, call)
    lines = assert_two_line_block(rc, out, err)
    assert lines[0] == "[BLOCK] run: zero test cases executed — pytest collected nothing."
    assert lines[1] == "[NEXT] point the target at real tests; an empty run is not a pass."
    assert not state_file(empty).exists()

    skipped = make_project(
        tmp_path / "skipped",
        body="import pytest\n\n\n@pytest.mark.skip\ndef test_later():\n    assert True\n",
    )
    rc, out, err = _run(skipped, cli, call)
    lines = assert_two_line_block(rc, out, err)
    assert "zero test cases executed — every collected test was skipped/deselected" in lines[0]
    assert not state_file(skipped).exists()


@pytest.mark.parametrize("cli", ["py", "go"])
def test_tree_mutation_during_run_blocks_and_preserves_receipt(
    cli: str, call, tmp_path: pathlib.Path
) -> None:
    body = (
        "from pathlib import Path\n"
        "def test_ok():\n"
        "    if Path('.git/mutate').exists():\n"
        "        Path('app.py').write_text('VALUE = 2\\n', encoding='utf-8')\n"
        "    assert True\n"
    )
    repo = make_project(tmp_path / "repo", body=body)
    rc, out, err = _run(repo, cli, call)
    assert rc == 0, (out, err)
    before = state_file(repo).read_bytes()
    _write(repo / ".git" / "mutate", "1\n")

    rc, out, err = _run(repo, cli, call)
    lines = assert_two_line_block(rc, out, err)
    assert lines[0] == (
        "[BLOCK] run: worktree changed while tests were running; no new receipt was issued."
    )
    assert lines[1].startswith(
        "[NEXT] stop concurrent edits or tracked output writes, then re-run `dfs-cli run`"
    )
    assert (repo / "app.py").read_text(encoding="utf-8") == "VALUE = 2\n"
    assert "verified:" not in out
    assert state_file(repo).read_bytes() == before

    fresh = make_project(tmp_path / "fresh", body=body)
    _write(fresh / ".git" / "mutate", "1\n")
    rc, out, err = _run(fresh, cli, call)
    assert_two_line_block(rc, out, err)
    assert not state_file(fresh).exists()


# ---------------------------------------------------------------------------
# 4. Targeted scope, validation, and preservation of old receipt fields
# ---------------------------------------------------------------------------


@pytest.mark.parametrize("cli", ["py", "go"])
def test_targeted_pass_does_not_impersonate_full_or_touch_receipt(
    cli: str, call, tmp_path: pathlib.Path
) -> None:
    repo = make_project(tmp_path / "repo")
    _write(repo / "tests" / "test_a.py", "def test_a():\n    assert True\n")
    _write(repo / "tests" / "test_b.py", "def test_b():\n    assert True\n")
    git(repo, "add", "-A")
    assert git(repo, "commit", "-m", "chore: add tests").returncode == 0
    rc, out, err = _run(repo, cli, call)
    assert rc == 0, (out, err)
    state = read_state(repo)
    assert state["target"] == "all"
    state["acceptance_key"] = "accepted-for-another-command"
    _write(state_file(repo), json.dumps(state, indent=2, ensure_ascii=False) + "\n")
    before = state_file(repo).read_bytes()

    _write(repo / "targeted.txt", "x\n")
    tree = worktree_tree_hash(repo)
    rc, out, err = _run(repo, cli, call, "tests/test_a.py")
    assert rc == 0, (out, err)
    assert f"targeted pass (no stop-gate receipt): tests/test_a.py @ tree {tree[:10]}" in out
    assert "[NEXT] run bare `dfs-cli run` (without a target path)" in out
    assert "verified:" not in out
    assert state_file(repo).read_bytes() == before

    rc, out, err = _stop(repo, cli, call)
    lines = assert_two_line_block(rc, out, err)
    assert "does not match the last verified tree" in lines[0]

    rc, out, err = _run(repo, cli, call)
    assert rc == 0, (out, err)
    assert f"verified: all @ tree {tree[:10]}" in out
    updated = read_state(repo)
    assert updated["acceptance_key"] == "accepted-for-another-command"
    assert updated["target"] == "all"
    assert updated["tree_hash"] == tree


@pytest.mark.parametrize("cli", ["py", "go"])
@pytest.mark.parametrize(
    "target,needle",
    [
        ("tests; rm -rf /", "shell metacharacters are not allowed"),
        ("../outside", "outside the repository root"),
        ("missing_dir/file.py", "does not exist relative to"),
        ("--capture=no", "bad usage"),
    ],
)
def test_invalid_targets_block_without_receipt(
    cli: str, target: str, needle: str, call, tmp_path: pathlib.Path
) -> None:
    repo = make_project(tmp_path / "repo")
    rc, out, err = _run(repo, cli, call, target)
    if needle == "bad usage":
        assert rc == 1
        lines = block_lines(err)
        assert len(lines) == 2, lines
        assert lines[0].startswith("[BLOCK] ") and lines[1].startswith("[NEXT] ")
        assert "bad usage" in lines[0] or "option-like" in lines[0]
    else:
        lines = assert_two_line_block(rc, out, err)
        assert needle in lines[0]
    assert "verified:" not in out
    assert not state_file(repo).exists()


# ---------------------------------------------------------------------------
# 5. Worktrees, tree shapes, branches, Unicode, corrupted and historical state
# ---------------------------------------------------------------------------


@pytest.mark.parametrize("writer", ["py", "go"])
def test_worktree_receipts_are_isolated(writer: str, call, tmp_path: pathlib.Path) -> None:
    repo = make_project(tmp_path / "main")
    linked = tmp_path / "linked"
    assert git(repo, "worktree", "add", "-b", "feat/wt", str(linked)).returncode == 0
    assert state_file(repo) != state_file(linked)
    reader = "go" if writer == "py" else "py"

    _write(repo / "main_only.py", "X = 1\n")
    assert _run(repo, writer, call)[0] == 0
    assert _stop(repo, reader, call) == (0, "", "")
    main_state = state_file(repo).read_bytes()

    _write(linked / "linked_only.py", "Y = 1\n")
    rc, out, err = _stop(linked, writer, call)
    lines = assert_two_line_block(rc, out, err)
    assert "verified=none" in lines[0]
    assert state_file(repo).read_bytes() == main_state

    assert _run(linked, reader, call)[0] == 0
    assert _stop(linked, writer, call) == (0, "", "")
    assert state_file(repo).read_bytes() == main_state


@pytest.mark.parametrize("cli", ["py", "go"])
def test_staged_unstaged_untracked_and_derived_test_scope(
    cli: str, call, tmp_path: pathlib.Path
) -> None:
    repo = make_project(tmp_path / "repo")
    _write(repo / "README.md", "# Changed\n")
    _write(
        repo / "tests" / "test_sample.py",
        "def test_ok():\n    assert True\n\ndef test_more():\n    assert True\n",
    )
    assert git(repo, "add", "README.md").returncode == 0
    _write(repo / "notes.txt", "note\n")
    tree = worktree_tree_hash(repo)

    rc, out, err = _run(repo, cli, call)
    assert rc == 0, (out, err)
    assert f"verified: tests/test_sample.py @ tree {tree[:10]}" in out
    state = read_state(repo)
    assert state["target"] == "tests/test_sample.py"
    assert state["tree_hash"] == tree
    assert _stop(repo, cli, call) == (0, "", "")

    assert git(repo, "add", "-A").returncode == 0
    assert _stop(repo, cli, call) == (0, "", "")
    _write(repo / "notes.txt", "changed\n")
    rc, out, err = _stop(repo, cli, call)
    lines = assert_two_line_block(rc, out, err)
    assert "does not match the last verified tree" in lines[0]


@pytest.mark.parametrize("cli", ["py", "go"])
def test_ignored_and_unicode_paths(cli: str, call, tmp_path: pathlib.Path) -> None:
    repo = make_project(tmp_path / "repo")
    _write(repo / ".gitignore", "build/\nignored.py\n")
    git(repo, "add", ".gitignore")
    assert git(repo, "commit", "-m", "chore: ignore artifacts").returncode == 0
    _write(repo / "ignored.py", "@pytest.mark.skip\ndef test_x():\n    assert False\n")
    _write(repo / "build" / "out.txt", "line\n" * 1000)
    assert _stop(repo, cli, call) == (0, "", "")

    unicode_test = _write(
        repo / "tests" / "目录" / "test_unicode.py",
        "def test_unicode():\n    assert True\n",
    )
    rc, out, err = _run(repo, cli, call)
    assert rc == 0, (out, err)
    tree = worktree_tree_hash(repo)
    assert f"verified: tests/目录/test_unicode.py @ tree {tree[:10]}" in out
    assert _stop(repo, cli, call) == (0, "", "")

    _write(
        unicode_test,
        "def test_unicode():\n    assert True\n\ndef test_more():\n    assert True\n",
    )
    rc, out, err = _stop(repo, cli, call)
    lines = assert_two_line_block(rc, out, err)
    assert "does not match the last verified tree" in lines[0]

    _write(
        repo / "tests" / "目录" / "test_skip_uni.py",
        "@pytest.mark.skip\ndef test_s():\n    assert True\n",
    )
    rc, out, err = _stop(repo, cli, call)
    lines = assert_two_line_block(rc, out, err)
    assert lines[0].startswith("[BLOCK] newly added skip marker: tests/目录/test_skip_uni.py:")


def test_go_handles_unicode_paths_with_default_git_quotepath(clis, call, tmp_path: pathlib.Path) -> None:
    repo = make_project(tmp_path / "repo")
    env = _strip_pythonpath(_isolated_git_env())
    env["GIT_CONFIG_GLOBAL"] = os.devnull
    env["PATH"] = str(_pytest_bin_dir()) + os.pathsep + env.get("PATH", "")
    env["PYTHONDONTWRITEBYTECODE"] = "1"
    _write(repo / "tests" / "目录" / "test_unicode.py", "def test_unicode():\n    assert True\n")
    proc = subprocess.run(
        [*clis["go"], "-C", str(repo), "run"],
        cwd=str(tmp_path),
        env=env,
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
        check=False,
    )
    assert proc.returncode == 0, (proc.stdout, proc.stderr)
    tree = worktree_tree_hash(repo)
    assert f"verified: tests/目录/test_unicode.py @ tree {tree[:10]}" in proc.stdout
    _write(repo / "tests" / "目录" / "test_skip_uni.py", "@pytest.mark.skip\ndef test_s():\n    assert True\n")
    proc = subprocess.run(
        [*clis["go"], "-C", str(repo), "check", "--mode", "stop"],
        cwd=str(tmp_path),
        env=env,
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
        check=False,
    )
    assert proc.returncode == 1
    assert "tests/目录/test_skip_uni.py" in proc.stderr


@pytest.mark.parametrize("cli", ["py", "go"])
def test_branch_switch_same_and_different_tree(cli: str, call, tmp_path: pathlib.Path) -> None:
    repo = make_project(tmp_path / "repo")
    _write(repo / "app.py", "VALUE = 1\n")
    assert _run(repo, cli, call)[0] == 0
    assert git(repo, "checkout", "-b", "feat/same").returncode == 0
    assert _stop(repo, cli, call) == (0, "", "")
    assert git(repo, "checkout", "-b", "feat/other").returncode == 0
    _write(repo / "extra.py", "X = 1\n")
    git(repo, "add", "extra.py")
    assert git(repo, "commit", "-m", "chore: extra file").returncode == 0
    rc, out, err = _stop(repo, cli, call)
    lines = assert_two_line_block(rc, out, err)
    assert "does not match the last verified tree" in lines[0]


@pytest.mark.parametrize("cli", ["py", "go"])
def test_corrupt_and_historical_state(cli: str, call, tmp_path: pathlib.Path) -> None:
    repo = make_project(tmp_path / "corrupt")
    state_file(repo).write_text("{not json", encoding="utf-8")
    assert _stop(repo, cli, call) == (0, "", "")
    assert state_file(repo).read_text(encoding="utf-8") == "{not json"

    _write(repo / "dirty.py", "X = 1\n")
    rc, out, err = _stop(repo, cli, call)
    lines = assert_two_line_block(rc, out, err)
    assert "verified=none" in lines[0]
    assert read_state(repo) == {
        "schema_version": "1",
        "tree_hash": "",
        "target": "",
        "verified_at": "",
        "fail_count": 1,
        "acceptance_key": "",
    }

    legacy = make_project(tmp_path / "legacy")
    _write(legacy / "dirty.py", "X = 1\n")
    tree = worktree_tree_hash(legacy)
    state_file(legacy).write_text(
        json.dumps({"tree_hash": tree, "target": "all", "verified_at": "2020-01-01T00:00:00+00:00"}) + "\n",
        encoding="utf-8",
    )
    assert _stop(legacy, cli, call) == (0, "", "")

    state_file(legacy).write_text(
        json.dumps({"tree_hash": "0" * 40, "fail_count": 2, "extra": "drop"}) + "\n",
        encoding="utf-8",
    )
    rc, out, err = _stop(legacy, cli, call)
    lines = assert_two_line_block(rc, out, err)
    assert lines[0].endswith("— 3 consecutive blocks")
    state = read_state(legacy)
    assert state["fail_count"] == 3
    assert state["tree_hash"] == "0" * 40
    assert "extra" not in state
    assert state["schema_version"] == "1"

    state_file(legacy).write_text(
        json.dumps({"tree_hash": "0" * 40, "fail_count": -5, "acceptance_key": "keep"}) + "\n",
        encoding="utf-8",
    )
    rc, out, err = _stop(legacy, cli, call)
    lines = assert_two_line_block(rc, out, err)
    assert lines[1].endswith("(attempt 1/3).")
    state = read_state(legacy)
    assert state["fail_count"] == 1 and state["acceptance_key"] == "keep"

    state_file(legacy).write_text("[1, 2]\n", encoding="utf-8")
    rc, out, err = _stop(legacy, cli, call)
    lines = assert_two_line_block(rc, out, err)
    assert "verified=none" in lines[0]
    assert lines[1].endswith("(attempt 1/3).")
    state = read_state(legacy)
    assert state["tree_hash"] == "" and state["fail_count"] == 1


# ---------------------------------------------------------------------------
# 6. Supported pytest markers and hook protocol
# ---------------------------------------------------------------------------


@pytest.mark.parametrize("marker", ["pytest.ini", "pyproject.toml", "setup.py", "tox.ini", "tests", "test"])
def test_supported_pytest_root_markers(marker: str, call, tmp_path: pathlib.Path) -> None:
    repo = make_project(tmp_path / f"marker-{marker}", marker=marker)
    for cli in ("py", "go"):
        rc, out, err = _run(repo, cli, call)
        assert rc == 0, (cli, out, err)
        assert "verified: all @ tree " in out
        assert _stop(repo, cli, call) == (0, "", "")


@pytest.mark.parametrize("cli", ["py", "go"])
def test_claude_hook_json_protocol(cli: str, call, tmp_path: pathlib.Path) -> None:
    repo = make_project(tmp_path / "repo")
    rc, out, err = call(cli, ["-C", str(repo), "check", "--mode", "stop", "--claude-hook"])
    assert (rc, out, err) == (0, "", "")
    _write(repo / "dirty.py", "X = 1\n")
    for attempt in (1, 2):
        rc, out, err = call(cli, ["-C", str(repo), "check", "--mode", "stop", "--claude-hook"])
        assert rc == 0 and err == ""
        reply = json.loads(out)
        assert set(reply) == {"decision", "reason"}
        assert reply["decision"] == "block"
        assert reply["reason"].startswith("[BLOCK] ") and "\n[NEXT] " in reply["reason"]
        assert f"(attempt {attempt}/3)." in reply["reason"]
    rc, out, err = call(cli, ["-C", str(repo), "check", "--mode", "stop", "--claude-hook"])
    assert rc == 0 and err == ""
    reply = json.loads(out)
    assert set(reply) == {"continue", "stopReason", "systemMessage"}
    assert reply["continue"] is False
    assert reply["stopReason"] == reply["systemMessage"]
    assert "3 consecutive blocks" in reply["stopReason"]
    assert read_state(repo)["fail_count"] == 3


# ---------------------------------------------------------------------------
# 7. Unsupported commands block explicitly with coverage gaps
# ---------------------------------------------------------------------------


@pytest.mark.parametrize(
    "args,needle",
    [
        (["check", "--mode", "pre-push"], "pre-push"),
    ],
)
def test_unsupported_commands_block_with_coverage_gaps(
    args: list[str], needle: str, call, tmp_path: pathlib.Path
) -> None:
    repo = make_project(tmp_path / "repo")
    rc, out, err = call("go", ["-C", str(repo), *args])
    lines = assert_two_line_block(rc, out, err)
    joined = "\n".join(lines)
    assert "coverage gap" in joined and needle in joined, joined
    assert "unsupported" in lines[0]
    assert not state_file(repo).exists()


def test_go_hook_invalid_config_returns_non_retry_json(call, tmp_path: pathlib.Path) -> None:
    repo = make_project(tmp_path / "repo")
    _write(repo / ".dfs.toml", "[tests\ncommand = 1\n")
    rc, out, err = call(
        "go", ["-C", str(repo), "check", "--mode", "stop", "--claude-hook"]
    )
    assert rc == 0 and err == ""
    reply = json.loads(out)
    assert reply["continue"] is False
    assert "not valid TOML" in reply["stopReason"]
    assert "[BLOCK] " in reply["stopReason"] and "\n[NEXT] " in reply["stopReason"]
    assert not state_file(repo).exists()


def test_go_hook_json_write_failure_blocks(
    go_binary: pathlib.Path, tmp_path: pathlib.Path
) -> None:
    """Intentional difference from v4.5.0 (#47): a lost Stop JSON reply must not return 0.

    Reproducer: run `check --mode stop --claude-hook` with stdout opened read-only so the
    blocking JSON write fails. The Go candidate previously ignored the write error and
    returned 0 with empty stdout, which hosts treat as a successful empty pass. The Go
    candidate must exit 1 with the two-line block on stderr; v4.5.0 exits 120 through an
    ignored stdout flush error rather than the binary 0/1 contract.
    """
    repo = make_project(tmp_path / "repo")
    _write(repo / "dirty.py", "X = 1\n")
    sink = tmp_path / "stdout.txt"
    sink.write_bytes(b"")
    env = _strip_pythonpath(_isolated_git_env())
    with open(sink, "rb") as readonly:
        proc = subprocess.run(
            [str(go_binary), "-C", str(repo), "check", "--mode", "stop", "--claude-hook"],
            stdout=readonly,
            stderr=subprocess.PIPE,
            text=True,
            encoding="utf-8",
            errors="replace",
            env=env,
            check=False,
        )
    lines = assert_two_line_block(proc.returncode, "", proc.stderr)
    assert lines[0].startswith("[BLOCK] failed to write Stop hook JSON: ")
    assert lines[1].startswith("[NEXT] ")
    assert sink.read_bytes() == b""
    state = read_state(repo)
    assert state["tree_hash"] == "" and state["fail_count"] == 1


def test_usage_errors_are_two_line_blocks(call, tmp_path: pathlib.Path) -> None:
    repo = make_project(tmp_path / "repo")
    for args in (["check", "--mode", "bogus"], ["frobnicate"]):
        rc, out, err = call("go", ["-C", str(repo), *args])
        lines = assert_two_line_block(rc, out, err)
        assert "bad usage" in lines[0]
        assert "dfs-cli --help" in lines[1]


def test_scoped_receipt_is_accepted_by_go_and_oracle_stop(call, tmp_path: pathlib.Path) -> None:
    repo = init_git_repo(tmp_path / "scoped-interop")
    for rel, text in {"pytest.ini": "[pytest]\n", "frontend/app.py": "VALUE = 1\n"}.items():
        _write(repo / rel, text)
    assert git(repo, "add", "-A").returncode == 0 and git(repo, "commit", "-m", "chore: seed scoped repo").returncode == 0
    # Frozen v4.5.0 rejects [tests.scopes]; the ignored local config stays out of tree_hash.
    exclude = git_dir(repo) / "info" / "exclude"
    exclude.write_text(exclude.read_text(encoding="utf-8") + "/.dfs.toml\n", encoding="utf-8", newline="\n")
    _write(repo / ".dfs.toml", '[tests]\ncommand = ["git", "--version"]\n[tests.scopes]\n[[tests.scopes.rules]]\nname = "frontend"\npaths = ["frontend/**"]\ncommand = ["git", "--version"]\n')
    base = _run(repo, "go", call); assert base[0] == 0 and "verified: all" in base[1], base
    _write(repo / "frontend" / "app.py", "VALUE = 2\n")
    rc, out, err = call("go", ["-C", str(repo), "run"], unset=("CI", "GITHUB_ACTIONS", "TF_BUILD", "BUILD_BUILDID"))
    tree = worktree_tree_hash(repo)
    state = read_state(repo)
    assert rc == 0 and f"verified: scoped:frontend @ tree {tree[:10]}" in out and (state["schema_version"], state["target"], state["tree_hash"]) == ("1", "scoped:frontend", tree), (out, err)
    assert _stop(repo, "go", call) == (0, "", "")
    assert (repo / ".dfs.toml").unlink() is None and worktree_tree_hash(repo) == tree and _stop(repo, "py", call) == (0, "", "")


def test_go_pi_hook_four_state_protocol(call, tmp_path: pathlib.Path) -> None:
    repo = make_project(tmp_path / "repo")
    hook = ["-C", str(repo), "check", "--mode", "stop", "--pi-hook"]
    rc, out, err = call("go", hook)
    assert (rc, err) == (0, "") and json.loads(out) == {"schema": "dfs-stop/1", "status": "clean"}
    _write(repo / "dirty.py", "X = 1\n")
    rc, out, err = call("go", hook)
    blocked = json.loads(out)
    assert (rc, err) == (0, "") and out.count("\n") == 1 and set(blocked) == {"schema", "status", "reason", "retry"}
    assert blocked["status"] == "blocked" and blocked["retry"] is True
    assert blocked["reason"].startswith("[BLOCK] ") and "\n[NEXT] " in blocked["reason"]
    run_rc, run_out, run_err = call("go", ["-C", str(repo), "run"])
    assert run_rc == 0, (run_out, run_err)
    before_state = state_file(repo).read_bytes()
    rc, out, err = call("go", hook)
    passed = json.loads(out)
    assert (rc, err) == (0, "") and out.count("\n") == 1 and set(passed) == {"schema", "status", "basis", "tree_hash"}
    assert passed["status"] == "pass" and passed["basis"] == "receipt"
    assert passed["tree_hash"] == read_state(repo)["tree_hash"] == worktree_tree_hash(repo)
    assert state_file(repo).read_bytes() == before_state
    assert call("go", ["-C", str(repo), "check", "--mode", "stop", "--claude-hook"]) == (0, "", "")
    _write(repo / ".dfs.toml", "[tests\ncommand = 1\n")
    rc, out, err = call("go", hook)
    unavailable = json.loads(out)
    assert (rc, err) == (0, "") and set(unavailable) == {"schema", "status", "reason"}
    assert unavailable["status"] == "unavailable" and unavailable["reason"].strip() and "[BLOCK]" not in unavailable["reason"]
    for extra in (["--claude-hook"], ["--mode", "ci"], ["--only", "hygiene"], ["--emit-baseline"],
                  ["--ratchet-guard"], ["--require-acceptance"], ["--structure-base", "HEAD"]):
        rc, out, err = call("go", ["-C", str(repo), "check", "--pi-hook", *extra])
        assert out == "" and "bad usage" in assert_two_line_block(rc, out, err)[0]
