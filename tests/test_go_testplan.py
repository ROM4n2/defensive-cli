"""PR3 contract tests: Go config, test entry/scope planning and engine matrix.

Each scenario builds an independent Git repository and runs the frozen v4.5.0 oracle or
the built Go candidate serially. The oracle is loaded from its isolated environment; the
checkout `src/` is never imported by these tests.
"""
from __future__ import annotations

import json
import os
import pathlib
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile

import pytest
from concurrent.futures import ThreadPoolExecutor

from conftest import _isolated_git_env, git

ROOT = pathlib.Path(__file__).resolve().parents[1]
GO_DIR = ROOT / "go"
ORACLE_VERSION = "4.5.0"
ORACLE_WHEEL_SHA256 = "59200a83df37ce36d2647b41ddeef312118b62e55906e7c8ff265b346f3ec2fc"
STATE_NAME = "dfs-state.json"


def _write(path: pathlib.Path, text: str) -> pathlib.Path:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(text, encoding="utf-8", newline="\n")
    return path


def _toml_array(values: list[str]) -> str:
    return json.dumps(values, ensure_ascii=False)


def _python_snippet(code: str) -> list[str]:
    return [sys.executable, "-c", code]


def _strip_pythonpath(env: dict[str, str]) -> dict[str, str]:
    env.pop("PYTHONPATH", None)
    env.pop("PYTEST_ADDOPTS", None)
    return env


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


def _build_go(tmp_path_factory: pytest.TempPathFactory, package: str, name: str) -> pathlib.Path:
    out_dir = tmp_path_factory.mktemp(name)
    binary = out_dir / (name + (".exe" if os.name == "nt" else ""))
    env = os.environ.copy()
    env["CGO_ENABLED"] = "0"
    env.pop("GOOS", None)
    env.pop("GOARCH", None)
    proc = subprocess.run(
        ["go", "-C", str(GO_DIR), "build", "-o", str(binary), package],
        env=env,
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
        check=False,
    )
    assert proc.returncode == 0, f"go build {package} failed:\n{proc.stdout}\n{proc.stderr}"
    return binary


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
    assert lines[0] == ORACLE_VERSION, f"oracle version is {lines[0]!r}"
    module = pathlib.Path(lines[1]).resolve()
    prefix = pathlib.Path(lines[2]).resolve()
    assert prefix in module.parents and ROOT / "src" not in module.parents, module
    return py


def _build_oracle(tmp_path_factory: pytest.TempPathFactory) -> pathlib.Path:
    wheel = ROOT / ".dfs" / "oracle" / "wheel" / f"dfs_cli-{ORACLE_VERSION}-py3-none-any.whl"
    base = tmp_path_factory.mktemp("oracle-testplan")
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
        subprocess.run(["uv", "build", "--wheel", "--out-dir", str(wheel_dir), str(src)], check=True)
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
        import hashlib

        assert hashlib.sha256(wheel.read_bytes()).hexdigest() == ORACLE_WHEEL_SHA256
    explicit = os.environ.get("DFS_ORACLE_PYTHON")
    candidates = [pathlib.Path(explicit)] if explicit else []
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
    return _build_go(tmp_path_factory, "./cmd/dfs-cli", "testplan-cli")


@pytest.fixture(scope="session")
def engine_stub(tmp_path_factory: pytest.TempPathFactory) -> pathlib.Path:
    return _build_go(tmp_path_factory, "./tests/enginestub", "enginestub")


@pytest.fixture(scope="session")
def clis(oracle_python: pathlib.Path, go_binary: pathlib.Path) -> dict[str, list[str]]:
    return {"py": [str(oracle_python), "-m", "dfs_cli"], "go": [str(go_binary)]}


@pytest.fixture
def call(clis: dict[str, list[str]], tmp_path: pathlib.Path):
    base = _strip_pythonpath(_isolated_git_env())
    gitconfig = _write(tmp_path / ".test-gitconfig", "[core]\n\tquotePath = false\n")
    base["GIT_CONFIG_GLOBAL"] = str(gitconfig)
    base["PATH"] = str(_pytest_bin_dir()) + os.pathsep + base.get("PATH", "")
    base["PYTHONDONTWRITEBYTECODE"] = "1"

    def _call(
        kind: str,
        args: list[str],
        *,
        env_extra: dict[str, str] | None = None,
        path_prefix: pathlib.Path | None = None,
        cwd: pathlib.Path | None = None,
    ) -> tuple[int, str, str]:
        env = dict(base)
        if path_prefix is not None:
            env["PATH"] = str(path_prefix) + os.pathsep + env["PATH"]
        if env_extra:
            env.update(env_extra)
        proc = subprocess.run(
            [*clis[kind], *args],
            cwd=str(cwd or tmp_path),
            env=env,
            capture_output=True,
            text=True,
            encoding="utf-8",
            errors="replace",
            check=False,
        )
        return proc.returncode, proc.stdout, proc.stderr

    return _call


def _stub_bin(tmp_path: pathlib.Path, stub: pathlib.Path, name: str) -> pathlib.Path:
    bin_dir = tmp_path / f"bin-{name}"
    bin_dir.mkdir(exist_ok=True)
    target = bin_dir / (name + (".exe" if os.name == "nt" else ""))
    shutil.copy2(stub, target)
    if os.name != "nt":
        target.chmod(0o755)
    return bin_dir


def _seed_repo(tmp_path: pathlib.Path, name: str, files: dict[str, str]) -> pathlib.Path:
    repo = tmp_path / name
    repo.mkdir(parents=True, exist_ok=True)
    env = _isolated_git_env()
    seeded = subprocess.run(
        [
            "git",
            "-C",
            str(repo),
            "-c",
            "user.name=Test User",
            "-c",
            "user.email=test@example.invalid",
            "init",
            "-b",
            "main",
        ],
        env=env,
        capture_output=True,
        text=True,
        check=False,
    )
    assert seeded.returncode == 0, seeded.stderr
    for rel, content in files.items():
        _write(repo / rel, content)
    assert git(repo, "add", "-A").returncode == 0
    assert git(
        repo, "-c", "user.name=Test User", "-c", "user.email=test@example.invalid",
        "commit", "-q", "-m", "chore: seed test-plan fixture",
    ).returncode == 0
    return repo


def _marker_files(marker: str) -> tuple[dict[str, str], str]:
    if marker == "pytest.ini":
        return {"pytest.ini": "[pytest]\n"}, "tests"
    if marker == "pyproject.toml":
        return {"pyproject.toml": "[tool.pytest.ini_options]\n"}, "tests"
    if marker == "setup.py":
        return {"setup.py": "# setup marker\n"}, "tests"
    if marker == "tox.ini":
        return {"tox.ini": "[pytest]\n"}, "tests"
    raise AssertionError(marker)


def _pytest_repo(tmp_path: pathlib.Path, name: str, marker: str = "pytest.ini") -> pathlib.Path:
    files, test_dir = _marker_files(marker)
    files[f"{test_dir}/test_sample.py"] = "def test_ok():\n    assert True\n"
    return _seed_repo(tmp_path, name, files)


def _git_dir(repo: pathlib.Path) -> pathlib.Path:
    proc = git(repo, "rev-parse", "--path-format=absolute", "--git-dir")
    if proc.returncode != 0:
        proc = git(repo, "rev-parse", "--absolute-git-dir")
    assert proc.returncode == 0, proc.stderr
    return pathlib.Path(proc.stdout.strip())


def _state_file(repo: pathlib.Path) -> pathlib.Path:
    return _git_dir(repo) / STATE_NAME


def _read_state(repo: pathlib.Path) -> dict:
    return json.loads(_state_file(repo).read_text(encoding="utf-8"))


def _worktree_tree_hash(repo: pathlib.Path) -> str:
    with tempfile.TemporaryDirectory(prefix="dfs-test-index-") as tmp:
        env = _isolated_git_env()
        env["GIT_INDEX_FILE"] = str(pathlib.Path(tmp) / "index")
        assert subprocess.run(["git", "-C", str(repo), "add", "-A"], env=env, capture_output=True).returncode == 0
        written = subprocess.run(
            ["git", "-C", str(repo), "write-tree"], env=env, capture_output=True, text=True, check=False
        )
        assert written.returncode == 0, written.stderr
        return written.stdout.strip()


def _block_lines(err: str) -> list[str]:
    return [line for line in err.splitlines() if line.strip() and not line.startswith("[RUN] ")]


def _assert_two_line_block(rc: int, out: str, err: str) -> list[str]:
    assert rc == 1, (rc, out, err)
    lines = _block_lines(err)
    assert len(lines) == 2, lines
    assert lines[0].startswith("[BLOCK] ") and lines[1].startswith("[NEXT] "), lines
    return lines


def _assert_same_block(left: tuple[int, str, str], right: tuple[int, str, str]) -> list[str]:
    lines_left = _assert_two_line_block(*left)
    lines_right = _assert_two_line_block(*right)
    assert lines_left == lines_right, (lines_left, lines_right)
    return lines_left


def _normalized_state(repo: pathlib.Path) -> dict:
    state = _read_state(repo)
    assert re.match(r"^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\+00:00$", state["verified_at"])
    state["verified_at"] = "<timestamp>"
    return state


def _run(cli: str, repo: pathlib.Path, call, *extra: str, **kwargs):
    return call(cli, ["-C", str(repo), "run", *extra], **kwargs)


def _parallel(func, items, workers: int = 2):
    with ThreadPoolExecutor(max_workers=min(workers, max(1, len(items)))) as pool:
        return [future.result() for future in [pool.submit(func, item) for item in items]]


def _stop(cli: str, repo: pathlib.Path, call):
    return call(cli, ["-C", str(repo), "check", "--mode", "stop"])


def _require_acceptance(cli: str, repo: pathlib.Path, call):
    return call(cli, ["-C", str(repo), "check", "--require-acceptance"])


# ---------------------------------------------------------------------------
# .dfs.toml decoding, explicit command priority, and gate wiring
# ---------------------------------------------------------------------------


def test_explicit_config_command_preempts_detection(call, tmp_path: pathlib.Path) -> None:
    script = _python_snippet("print('1 passed')\nprint('explicit-command-ran')")
    repo = _seed_repo(
        tmp_path,
        "explicit",
        {
            "go.mod": "module example.com/demo\n\ngo 1.22\n",
            "package.json": '{"name": "demo"}\n',
            ".dfs.toml": f"[tests]\ncommand = {_toml_array(script)}\n",
        },
    )
    results = {}
    for cli in ("py", "go"):
        rc, out, err = _run(cli, repo, call)
        assert rc == 0, (cli, out, err)
        assert "explicit-command-ran" in out
        tree = _worktree_tree_hash(repo)
        assert f"verified: all @ tree {tree[:10]}" in out
        results[cli] = _normalized_state(repo)
        assert results[cli]["target"] == "all"
    assert results["go"] == results["py"]


@pytest.mark.parametrize(
    "body,needle",
    [
        ("[tests\ncommand = 1\n", "not valid TOML"),
        ('[run]\ncommand = ["pytest", "-q"]\n', "unknown section [run] in .dfs.toml (did you mean [tests]?)"),
        ('[tests]\ncmd = ["pytest"]\n', "unknown key(s) in [tests]: cmd"),
        ('[tests]\nresume = "yes"\n', "tests.resume must be a boolean"),
        ("[tests]\nacceptance_command = []\n", "tests.acceptance_command must contain an executable"),
    ],
)
def test_config_errors_block_without_retry(body: str, needle: str, call, tmp_path: pathlib.Path) -> None:
    repo = _seed_repo(tmp_path, "bad-config", {".dfs.toml": body})

    def check_cli(cli: str) -> list[str]:
        rc, out, err = _run(cli, repo, call)
        lines = _assert_two_line_block(rc, out, err)
        assert needle in err, (cli, lines)
        assert "fix .dfs.toml so it parses" in lines[1]
        return lines

    run_lines, go_lines = _parallel(check_cli, ["py", "go"])
    assert go_lines[1] == run_lines[1]
    if needle == "unknown key(s) in [tests]: cmd":
        # Intentional ADR-0005 difference: Go adds the [tests.scopes] schema, so its
        # allowed-key list is exactly the oracle's list plus ", scopes".
        assert run_lines[0] == (
            "[BLOCK] run: cannot load .dfs.toml — unknown key(s) in [tests]: cmd "
            "(allowed: acceptance_command, command, fast_command, resume, reuse_full, run_timeout_s)"
        )
        assert go_lines[0] == run_lines[0][:-1] + ", scopes)"
    elif needle != "not valid TOML":
        assert go_lines[0] == run_lines[0]
    assert not _state_file(repo).exists()


def test_config_gate_overrides_drive_stop_like_oracle(call, tmp_path: pathlib.Path) -> None:
    body = (
        "[gate]\n"
        "max_files = 1\n"
        "max_stop_failures = 2\n"
        'protected_paths = ["secrets/**"]\n'
        'skip_markers = ["NOQA"]\n'
    )

    def run_cli(cli: str) -> None:
        repo = _seed_repo(tmp_path / cli, "repo", {".dfs.toml": body})
        assert _stop(cli, repo, call) == (0, "", "")
        _write(repo / "secrets" / "key.txt", "secret\n")
        rc, out, err = _stop(cli, repo, call)
        lines = _assert_two_line_block(rc, out, err)
        assert lines[0] == "[BLOCK] protected path modified: secrets/key.txt"
        assert lines[1].endswith("(attempt 1/2).")
        (repo / "secrets" / "key.txt").unlink()

        _write(repo / "a.txt", "A\n")
        _write(repo / "b.txt", "B\n")
        rc, out, err = _stop(cli, repo, call)
        lines = _assert_two_line_block(rc, out, err)
        assert "diff budget exceeded: 2 file(s) / 2 line(s) (limit 1 / 900)" in lines[0]
        assert lines[0].endswith("— 2 consecutive blocks")
        assert lines[1] == "[NEXT] do not modify files again; stop and report the blocker to the user now."
        (repo / "a.txt").unlink()
        (repo / "b.txt").unlink()
        assert _stop(cli, repo, call) == (0, "", "")

        _write(repo / "dirty.txt", "x = 1  # NOQA\n")
        rc, out, err = _stop(cli, repo, call)
        lines = _assert_two_line_block(rc, out, err)
        assert lines[0] == "[BLOCK] newly added skip marker: dirty.txt:1: 'NOQA'"

    _parallel(run_cli, ["py", "go"])


# ---------------------------------------------------------------------------
# Fast command vs. full run vs. independent acceptance
# ---------------------------------------------------------------------------


def _fast_acceptance_scenario(cli: str, repo: pathlib.Path, call) -> tuple[str, str]:
    rc, out, err = _run(cli, repo, call)
    assert rc == 0, (cli, out, err)
    assert "fast-ran" in out and "verified: fast @ tree" in out
    tree = _worktree_tree_hash(repo)
    assert _read_state(repo)["target"] == "fast"

    rc, out, err = _require_acceptance(cli, repo, call)
    lines = _assert_two_line_block(rc, out, err)
    assert lines[0] == "[BLOCK] no acceptance receipt matches this worktree."
    assert lines[1] == "[NEXT] run `dfs-cli run --acceptance` to execute the repository's acceptance command."

    rc, out, err = _run(cli, repo, call, "--acceptance")
    assert rc == 0, (cli, out, err)
    assert "acceptance-ran" in out
    assert "verified (repository): acceptance @ tree" in out
    state = _normalized_state(repo)
    assert state["target"] == "acceptance" and state["tree_hash"] == tree
    assert len(_read_state(repo)["acceptance_key"]) == 64
    acceptance_key = _read_state(repo)["acceptance_key"]
    rc, out, err = _require_acceptance(cli, repo, call)
    assert rc == 0 and err == ""
    assert out == f"[PASS] acceptance: current worktree {tree[:10]} has a local acceptance receipt.\n"

    if cli == "go":
        rc, out, err = _run(cli, repo, call)
        assert rc == 0 and "fast-ran" in out, (cli, out, err)
        assert _read_state(repo)["acceptance_key"] == acceptance_key
        _write(repo / "app.py", "VALUE = 2\n")
        rc, out, err = _require_acceptance(cli, repo, call)
        _assert_two_line_block(rc, out, err)
    return tree, acceptance_key


def test_fast_command_and_acceptance_are_independent(call, tmp_path: pathlib.Path) -> None:
    quick = _python_snippet("print('quick-ran')\nprint('1 passed')")
    fast = _python_snippet("print('fast-ran')\nprint('1 passed')")
    acceptance = _python_snippet("print('acceptance-ran')\nprint('1 passed')")
    body = (
        "[tests]\n"
        f"command = {_toml_array(quick)}\n"
        f"fast_command = {_toml_array(fast)}\n"
        f"acceptance_command = {_toml_array(acceptance)}\n"
    )

    def run_cli(cli: str) -> tuple[str, str]:
        repo = _seed_repo(tmp_path / cli, "repo", {".dfs.toml": body, "app.py": "VALUE = 1\n"})
        return _fast_acceptance_scenario(cli, repo, call)

    results = _parallel(run_cli, ["py", "go"])
    assert results[0] == results[1], results

    missing = _seed_repo(
        tmp_path,
        "missing-acceptance",
        {".dfs.toml": f"[tests]\ncommand = {_toml_array(quick)}\n"},
    )
    for cli in ("py", "go"):
        rc, out, err = _run(cli, missing, call, "--acceptance")
        lines = _assert_two_line_block(rc, out, err)
        assert lines == [
            "[BLOCK] run: no repository acceptance command is configured.",
            "[NEXT] configure `[tests] acceptance_command` in .dfs.toml.",
        ]
        rc, out, err = _require_acceptance(cli, missing, call)
        lines = _assert_two_line_block(rc, out, err)
        assert lines == [
            "[BLOCK] no repository acceptance command is configured.",
            "[NEXT] configure `[tests] acceptance_command` in .dfs.toml.",
        ]


def test_acceptance_rejects_targets_empty_runs_and_tree_changes(call, tmp_path: pathlib.Path) -> None:
    quick = _python_snippet("print('1 passed')")
    acceptance = _python_snippet("print('1 passed')")
    body = (
        "[tests]\n"
        f"command = {_toml_array(quick)}\n"
        f"acceptance_command = {_toml_array(acceptance)}\n"
    )
    repo = _seed_repo(tmp_path, "acceptance-errors", {".dfs.toml": body})
    for cli in ("go",):
        rc, out, err = _run(cli, repo, call, "--acceptance", "README.md")
        lines = _assert_two_line_block(rc, out, err)
        assert lines == [
            "[BLOCK] run: --acceptance cannot be combined with a target.",
            "[NEXT] run `dfs-cli run --acceptance` without a path.",
        ]
        assert not _state_file(repo).exists()

    empty_body = (
        "[tests]\n"
        f"command = {_toml_array(quick)}\n"
        f"acceptance_command = {_toml_array([sys.executable, '-m', 'pytest', '-q'])}\n"
    )
    empty_repo = _seed_repo(tmp_path, "acceptance-empty", {".dfs.toml": empty_body, "module.py": "VALUE = 1\n"})
    for cli in ("go",):
        rc, out, err = _run(cli, empty_repo, call, "--acceptance")
        lines = _assert_two_line_block(rc, out, err)
        assert lines == [
            "[BLOCK] run: zero test cases executed — pytest collected nothing.",
            "[NEXT] configure a command that runs real checks; an empty run is not a pass.",
        ]
        assert not _state_file(empty_repo).exists()

    mutate = _python_snippet(
        "from pathlib import Path\n"
        "if Path('.git/mutate').exists():\n"
        "    Path('app.py').write_text('VALUE = 2\\n', encoding='utf-8')\n"
        "print('1 passed')"
    )
    for cli in ("go",):
        mutate_repo = _seed_repo(
            tmp_path / cli,
            "acceptance-mutate",
            {
                "app.py": "VALUE = 1\n",
                ".dfs.toml": f"[tests]\ncommand = {_toml_array(quick)}\nacceptance_command = {_toml_array(mutate)}\n",
            },
        )
        _write(mutate_repo / ".git" / "mutate", "1\n")
        rc, out, err = _run(cli, mutate_repo, call, "--acceptance")
        lines = _assert_two_line_block(rc, out, err)
        assert lines[0] == "[BLOCK] run: worktree changed while tests were running; no new receipt was issued."
        assert not _state_file(mutate_repo).exists()


# ---------------------------------------------------------------------------
# Flat pytest, root markers and read-only discovery
# ---------------------------------------------------------------------------


def test_flat_pytest_discover_and_bare_run(call, tmp_path: pathlib.Path) -> None:
    files = {
        "calc.py": "def square(n):\n    return n * n\n",
        "test_calc.py": "from calc import square\n\ndef test_negative():\n    assert square(-3) == 9\n",
    }
    def run_cli(cli: str) -> None:
        repo = _seed_repo(tmp_path / cli, "flat", files)
        before = git(repo, "status", "--porcelain", "--untracked-files=all").stdout
        rc, out, err = _run(cli, repo, call, "--discover")
        assert rc == 0, (cli, err)
        assert "Root entry: flat pytest suite (no tests executed)." in out
        assert "[NEXT] run `dfs-cli run` to verify the whole pytest suite." in out
        assert not _state_file(repo).exists()
        assert git(repo, "status", "--porcelain", "--untracked-files=all").stdout == before

        rc, out, err = _run(cli, repo, call)
        assert rc == 0, (cli, out, err)
        tree = _worktree_tree_hash(repo)
        assert f"verified: all @ tree {tree[:10]}" in out
        assert not (repo / ".dfs.toml").exists()
        assert git(repo, "status", "--porcelain", "--untracked-files=all").stdout == before == ""

    _parallel(run_cli, ["py", "go"])


def test_flat_pytest_scope_guards_and_zero_cases(call, tmp_path: pathlib.Path) -> None:
    files = {
        "calc.py": "def square(n):\n    return n * n\n",
        "test_calc.py": "from calc import square\n\ndef test_negative():\n    assert square(-3) == 9\n",
        "other_test.py": "def test_failure():\n    assert False\n",
    }
    dirty_repo = _seed_repo(tmp_path, "flat-dirty", files)
    for cli in ("go",):
        rc, out, err = _run(cli, dirty_repo, call, "test_calc.py")
        assert rc == 0 and "targeted pass (no stop-gate receipt): test_calc.py @ tree" in out, (cli, out, err)
        assert not _state_file(dirty_repo).exists()
        _write(dirty_repo / "test_calc.py", files["test_calc.py"] + "\n# dirty working copy\n")
        rc, out, err = _run(cli, dirty_repo, call)
        lines = _assert_two_line_block(rc, out, err)
        assert "test_failure" in out and "exited 1" in lines[0]
        assert not _state_file(dirty_repo).exists()

    zero = _seed_repo(tmp_path, "flat-zero", {"test_empty.py": "# no test functions\n"})
    for cli in ("go",):
        rc, out, err = _run(cli, zero, call)
        lines = _assert_two_line_block(rc, out, err)
        assert lines[0] == "[BLOCK] run: zero test cases executed — pytest collected nothing."
        assert not _state_file(zero).exists()


@pytest.mark.parametrize("marker", ["pytest.ini", "pyproject.toml"])
def test_root_pytest_markers_auto_detect(marker: str, call, tmp_path: pathlib.Path) -> None:
    clis = ("py", "go") if marker == "pyproject.toml" else ("go",)

    def run_cli(cli: str) -> None:
        repo = _pytest_repo(tmp_path / cli, "repo", marker)
        rc, out, err = _run(cli, repo, call)
        assert rc == 0, (cli, out, err)
        assert "verified: all @ tree " in out
        assert _read_state(repo)["target"] == "all"

    _parallel(run_cli, list(clis))


def test_rootless_repo_blocks_and_discover_is_read_only(call, tmp_path: pathlib.Path) -> None:
    files = {
        "server/go.mod": "module example.com/server\n\ngo 1.22\n",
        "web/package.json": '{"name": "web"}\n',
        "api/pyproject.toml": "[project]\nname = 'api'\n",
    }
    for ignored in ("fixtures/sample", "testdata/example", "node_modules/dep", "vendor/dep", ".hidden"):
        files[f"{ignored}/package.json"] = "{}\n"
    repo = _seed_repo(tmp_path, "rootless", files)
    before = git(repo, "status", "--porcelain", "--untracked-files=all").stdout
    for cli in ("py", "go"):
        rc, out, err = _run(cli, repo, call)
        lines = _assert_two_line_block(rc, out, err)
        assert lines == [
            "[BLOCK] run: non-flat repository without a root test manifest.",
            "[NEXT] use --discover if this repo has nested test projects, or set [tests].command in .dfs.toml for the intended suite(s).",
        ]
        rc, out, err = _run(cli, repo, call, "--discover")
        assert rc == 0 and err == "", (cli, out, err)
        assert [line.strip() for line in out.splitlines() if line.startswith("  ")] == [
            "api (python)",
            "server (go)",
            "web (node)",
        ]
        assert "no tests executed" in out
        assert "[NEXT] set [tests].command in .dfs.toml for the intended suite(s)." in out
        assert not _state_file(repo).exists()
        assert git(repo, "status", "--porcelain", "--untracked-files=all").stdout == before

    deep_files = {"server/go.mod": "module example.com/server\n", "server/a/b/c/d/e/f/x.txt": "deep\n"}
    deep = _seed_repo(tmp_path, "deep", deep_files)
    for cli in ("py", "go"):
        rc, out, err = _run(cli, deep, call, "--discover")
        lines = _assert_two_line_block(rc, out, err)
        assert lines == [
            "[BLOCK] discover: subproject discovery exceeded depth 6.",
            "[NEXT] set [tests].command in .dfs.toml for the intended suite(s).",
        ]


def test_rootless_explicit_command_and_scoped_go_target(call, tmp_path: pathlib.Path) -> None:
    command = _python_snippet("print('1 passed')\nprint('explicit-in-rootless')")
    explicit_repo = _seed_repo(
        tmp_path,
        "rootless-explicit",
        {
            "server/go.mod": "module example.com/server\n",
            "web/package.json": "{}\n",
            ".dfs.toml": f"[tests]\ncommand = {_toml_array(command)}\n",
        },
    )
    for cli in ("go",):
        rc, out, err = _run(cli, explicit_repo, call)
        assert rc == 0 and "explicit-in-rootless" in out, (cli, out, err)
        assert _read_state(explicit_repo)["target"] == "all"

    files = {
        "server/inner/go.mod": "module example.com/inner\n\ngo 1.22\n",
        "server/inner/inner_test.go": 'package inner\n\nimport "testing"\n\nfunc TestInner(t *testing.T) {}\n',
        "web/package.json": "{}\n",
    }
    scoped_repo = _seed_repo(tmp_path, "rootless-go", files)
    for cli in ("go",):
        rc, out, err = _run(cli, scoped_repo, call, "server/inner/...")
        assert rc == 0, (cli, out, err)
        assert "targeted pass (no stop-gate receipt): ./server/inner/... @ tree" in out
        assert not _state_file(scoped_repo).exists()


# ---------------------------------------------------------------------------
# Go modules, nested modules, target normalization and -C base
# ---------------------------------------------------------------------------


def _go_files(failing_nested: bool = False) -> dict[str, str]:
    bridge = (
        'package bridge\n\nimport "testing"\n\nfunc TestBridge(t *testing.T) {\n\tt.Fatal("bridge broke")\n}\n'
        if failing_nested
        else 'package bridge\n\nimport "testing"\n\nfunc TestBridge(t *testing.T) {}\n'
    )
    return {
        "go.mod": "module example.com/demo\n\ngo 1.22\n",
        "root_test.go": 'package demo\n\nimport "testing"\n\nfunc TestRoot(t *testing.T) {}\n',
        "internal/memory/store_test.go": 'package memory\n\nimport "testing"\n\nfunc TestStore(t *testing.T) {}\n',
        "internal/empty/empty.go": "package empty\n",
        "desktop/go.mod": "module example.com/desktop\n\ngo 1.22\n",
        "desktop/bridge/bridge_test.go": bridge,
    }


def test_go_bare_run_expands_nested_modules_and_preserves_cache(call, tmp_path: pathlib.Path) -> None:
    def run_cli(cli: str) -> None:
        repo = _seed_repo(tmp_path / cli, "go-modules", _go_files())
        tree = _worktree_tree_hash(repo)
        rc, out, err = _run(cli, repo, call)
        assert rc == 0, (cli, out, err)
        assert "== go module . ==" in out and "== go module desktop ==" in out
        assert f"verified: all @ tree {tree[:10]}" in out
        assert _read_state(repo)["target"] == "all"
        if cli == "go":
            rc, out, err = _run(cli, repo, call)
            assert rc == 0, (out, err)
            assert "(cached)" in out, out

    _parallel(run_cli, ["py", "go"])


def test_go_nested_module_failure_never_writes_all_receipt(call, tmp_path: pathlib.Path) -> None:
    def run_cli(cli: str) -> None:
        repo = _seed_repo(tmp_path / cli, "go-fail", _go_files(failing_nested=True))
        rc, out, err = _run(cli, repo, call)
        lines = _assert_two_line_block(rc, out, err)
        assert lines == [
            "[BLOCK] run: go test failed in module(s): desktop (exit 1).",
            "[NEXT] fix the failure above, then re-run `dfs-cli run`.",
        ]
        assert "bridge broke" in out
        assert out.index("== go module . ==") < out.index("== go module desktop ==")
        assert not _state_file(repo).exists()

    _parallel(run_cli, ["py", "go"])


def test_go_targets_and_dash_c_base(call, tmp_path: pathlib.Path) -> None:
    target_cases = [
        ("internal/memory", "./internal/memory", True),
        ("...", "./...", False),
    ]

    def run_cli(cli: str) -> None:
        repo = _seed_repo(tmp_path / cli, "go-targets", _go_files())
        tree = _worktree_tree_hash(repo)
        invalid_targets = ("../outside", "root_test.go/...") if cli == "go" else ("../outside",)
        for target in invalid_targets:
            rc, out, err = _run(cli, repo, call, target)
            _assert_two_line_block(rc, out, err)
            assert not _state_file(repo).exists()
        for target, label, targeted in target_cases:
            rc, out, err = _run(cli, repo, call, target)
            assert rc == 0, (cli, target, out, err)
            if targeted:
                assert f"targeted pass (no stop-gate receipt): {label} @ tree {tree[:10]}" in out
                assert not _state_file(repo).exists()
            else:
                assert f"verified: {label} @ tree {tree[:10]}" in out
                assert _read_state(repo)["target"] == label

        rc, out, err = call(cli, ["-C", str(repo / "desktop"), "run", "./bridge"])
        assert rc == 0, (cli, out, err)
        assert f"targeted pass (no stop-gate receipt): ./desktop/bridge @ tree {tree[:10]}" in out

    _parallel(run_cli, ["py", "go"])


def test_go_ok_line_and_no_test_files_is_not_an_empty_run(call, tmp_path: pathlib.Path) -> None:
    files = {
        "go.mod": "module example.com/demo\n\ngo 1.22\n",
        "main.go": "package main\n",
        "sub/sub_test.go": 'package sub\n\nimport "testing"\n\nfunc TestSub(t *testing.T) {}\n',
    }
    repo = _seed_repo(tmp_path, "go-mixed", files)
    for cli in ("go",):
        rc, out, err = _run(cli, repo, call)
        assert rc == 0, (cli, out, err)
        assert "ok  \texample.com/demo/sub" in out or "ok  example.com/demo/sub" in out
        assert "[no test files]" in out
        assert "verified: all @ tree " in out
        assert _read_state(repo)["target"] == "all"

    only_empty = {"go.mod": "module example.com/demo\n\ngo 1.22\n", "main.go": "package main\n"}
    empty_repo = _seed_repo(tmp_path, "go-empty", only_empty)
    for cli in ("go",):
        rc, out, err = _run(cli, empty_repo, call)
        lines = _assert_two_line_block(rc, out, err)
        assert lines[0] == "[BLOCK] run: zero test cases executed — go test found no test files."
        assert not _state_file(empty_repo).exists()


# ---------------------------------------------------------------------------
# Node engine entry
# ---------------------------------------------------------------------------


def test_node_engine_detection_zero_cases_and_failure(
    call, tmp_path: pathlib.Path, engine_stub: pathlib.Path
) -> None:
    bin_dir = _stub_bin(tmp_path, engine_stub, "npm")

    def run_cli(cli: str) -> None:
        repo = _seed_repo(tmp_path / cli, "node", {"package.json": '{"name": "demo"}\n'})
        rc, out, err = _run(cli, repo, call, path_prefix=bin_dir)
        assert rc == 0, (cli, out, err)
        assert "verified: all @ tree " in out
        assert _read_state(repo)["target"] == "all"

    _parallel(run_cli, ["py", "go"])

    zero = _seed_repo(tmp_path, "node-zero", {"package.json": '{"name": "demo"}\n'})
    for cli in ("go",):
        rc, out, err = _run(
            cli, zero, call, path_prefix=bin_dir, env_extra={"DFS_ENGINE_STUB_OUTPUT": "0 passing (2ms)\n"}
        )
        lines = _assert_two_line_block(rc, out, err)
        assert lines == [
            "[BLOCK] run: zero test cases executed — node test runner reported 0 passing.",
            "[NEXT] point the target at real tests; an empty run is not a pass.",
        ]
        assert not _state_file(zero).exists()

    failing = _seed_repo(tmp_path, "node-fail", {"package.json": '{"name": "demo"}\n'})
    for cli in ("go",):
        rc, out, err = _run(
            cli,
            failing,
            call,
            path_prefix=bin_dir,
            env_extra={"DFS_ENGINE_STUB_OUTPUT": "boom\n", "DFS_ENGINE_STUB_EXIT": "2"},
        )
        lines = _assert_two_line_block(rc, out, err)
        assert lines[0] == "[BLOCK] run: `npm test --silent` exited 2."
        assert lines[1] == "[NEXT] fix the failure above, then re-run `dfs-cli run`."
        assert not _state_file(failing).exists()
