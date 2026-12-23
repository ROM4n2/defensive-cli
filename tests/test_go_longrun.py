"""Long-running feedback: shard resume, soft timeouts and local Go full-suite reuse.

The frozen v4.5.0 oracle and the Go candidate exercise the same fixtures in separate
repositories. Reuse cases clear CI variables for the child CLI only, as v4.5.0 never
reads local full-suite caches in CI.
"""
from __future__ import annotations

import hashlib
import json
import os
import pathlib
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
PROGRESS_NAME = "dfs-run-progress.json"
LAST_PASS_NAME = "dfs-run-last-pass.json"
REUSE_ENV_KEYS = ("CI", "GITHUB_ACTIONS", "TF_BUILD", "BUILD_BUILDID")


def _write(path: pathlib.Path, text: str) -> pathlib.Path:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(text, encoding="utf-8", newline="\n")
    return path


def _toml_array(values: list[str]) -> str:
    return json.dumps(values, ensure_ascii=False)


def _strip_pythonpath(env: dict[str, str]) -> dict[str, str]:
    env.pop("PYTHONPATH", None)
    env.pop("PYTEST_ADDOPTS", None)
    for key in REUSE_ENV_KEYS:
        env.pop(key, None)
    env["GOFLAGS"] = ""
    env["GOWORK"] = "off"
    return env


def _pytest_bin_dir() -> pathlib.Path:
    bindir = pathlib.Path(sys.executable).resolve().parent
    names = ("pytest.exe", "pytest") if os.name == "nt" else ("pytest",)
    if any((bindir / name).is_file() for name in names):
        return bindir
    for directory in os.environ.get("PATH", "").split(os.pathsep):
        if directory and any((pathlib.Path(directory) / name).is_file() for name in names):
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
        env=env, capture_output=True, text=True, encoding="utf-8", errors="replace", check=False,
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
        [str(py), "-c", code], env=_strip_pythonpath(_isolated_git_env()),
        capture_output=True, text=True, encoding="utf-8", errors="replace", check=False,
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
    base = tmp_path_factory.mktemp("oracle-longrun")
    if not wheel.is_file():
        archive = base / "v4.5.0.tar"
        subprocess.run(
            ["git", "-C", str(ROOT), "archive", "--format=tar", "-o", str(archive), "v4.5.0"],
            check=True, capture_output=True,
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
        check=True, capture_output=True, text=True,
    )
    return py


@pytest.fixture(scope="session")
def oracle_python(tmp_path_factory: pytest.TempPathFactory) -> pathlib.Path:
    wheel = ROOT / ".dfs" / "oracle" / "wheel" / f"dfs_cli-{ORACLE_VERSION}-py3-none-any.whl"
    if wheel.is_file():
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
    return _build_go(tmp_path_factory, "./cmd/dfs-cli", "longrun-cli")


@pytest.fixture(scope="session")
def clis(oracle_python: pathlib.Path, go_binary: pathlib.Path) -> dict[str, list[str]]:
    return {"py": [str(oracle_python), "-m", "dfs_cli"], "go": [str(go_binary)]}


@pytest.fixture(scope="session")
def pytest_stub(tmp_path_factory: pytest.TempPathFactory) -> pathlib.Path:
    built = _build_go(tmp_path_factory, "./tests/enginestub", "enginestub-stub")
    target = tmp_path_factory.mktemp("pytest-stub") / ("pytest.exe" if os.name == "nt" else "pytest")
    shutil.copyfile(built, target)
    target.chmod(0o755)
    return target


@pytest.fixture(scope="session")
def go_stub_dir(tmp_path_factory: pytest.TempPathFactory) -> pathlib.Path:
    built = _build_go(tmp_path_factory, "./tests/enginestub", "enginestub-go")
    directory = tmp_path_factory.mktemp("fake-go-bin")
    name = "go.exe" if os.name == "nt" else "go"
    target = directory / name
    shutil.copyfile(built, target)
    target.chmod(0o755)
    compiler = directory / ("compile.exe" if os.name == "nt" else "compile")
    compiler.write_bytes(b"fake-compiler")
    return directory


class _Caller:
    def __init__(self, clis: dict[str, list[str]], base: dict[str, str], cwd: pathlib.Path) -> None:
        self.clis = clis
        self.base = base
        self.cwd = cwd

    def __call__(
        self,
        kind: str,
        args: list[str],
        *,
        env_extra: dict[str, str] | None = None,
    ) -> tuple[int, str, str]:
        env = dict(self.base)
        if env_extra:
            env.update(env_extra)
        proc = subprocess.run(
            [*self.clis[kind], *args], cwd=str(self.cwd), env=env,
            capture_output=True, text=True, encoding="utf-8", errors="replace", check=False,
        )
        return proc.returncode, proc.stdout, proc.stderr

    def with_path(self, directory: pathlib.Path) -> "_Caller":
        base = dict(self.base)
        base["PATH"] = str(directory) + os.pathsep + base.get("PATH", "")
        base["DFS_ENGINE_STUB_FAKE_GO"] = "1"
        base["DFS_ENGINE_STUB_FAIL_ENV"] = "FAIL_TEST"
        return _Caller(self.clis, base, self.cwd)


@pytest.fixture
def call(clis: dict[str, list[str]], tmp_path: pathlib.Path) -> _Caller:
    base = _strip_pythonpath(_isolated_git_env())
    gitconfig = _write(tmp_path / ".test-gitconfig", "[core]\n\tquotePath = false\n")
    base["GIT_CONFIG_GLOBAL"] = str(gitconfig)
    base["PATH"] = str(_pytest_bin_dir()) + os.pathsep + base.get("PATH", "")
    base["PYTHONDONTWRITEBYTECODE"] = "1"
    return _Caller(clis, base, tmp_path)


@pytest.fixture
def fake_call(call: _Caller, go_stub_dir: pathlib.Path) -> _Caller:
    return call.with_path(go_stub_dir)


def _seed_repo(tmp_path: pathlib.Path, name: str, files: dict[str, str]) -> pathlib.Path:
    repo = tmp_path / name
    repo.mkdir(parents=True, exist_ok=True)
    env = _isolated_git_env()
    seeded = subprocess.run(
        ["git", "-C", str(repo), "-c", "user.name=Test User", "-c", "user.email=test@example.invalid",
         "init", "-b", "main"],
        env=env, capture_output=True, text=True, check=False,
    )
    assert seeded.returncode == 0, seeded.stderr
    for rel, content in files.items():
        _write(repo / rel, content)
    assert git(repo, "add", "-A").returncode == 0
    assert git(
        repo, "-c", "user.name=Test User", "-c", "user.email=test@example.invalid",
        "commit", "-q", "-m", "chore: seed longrun fixture",
    ).returncode == 0
    return repo


def _git_dir(repo: pathlib.Path) -> pathlib.Path:
    proc = git(repo, "rev-parse", "--path-format=absolute", "--git-dir")
    if proc.returncode != 0:
        proc = git(repo, "rev-parse", "--absolute-git-dir")
    assert proc.returncode == 0, proc.stderr
    return pathlib.Path(proc.stdout.strip())


def _state_file(repo: pathlib.Path) -> pathlib.Path:
    return _git_dir(repo) / STATE_NAME


def _progress_file(repo: pathlib.Path) -> pathlib.Path:
    return _git_dir(repo) / PROGRESS_NAME


def _last_pass_file(repo: pathlib.Path) -> pathlib.Path:
    return _git_dir(repo) / LAST_PASS_NAME


def _read_json(path: pathlib.Path) -> dict:
    return json.loads(path.read_text(encoding="utf-8"))


def _read_state(repo: pathlib.Path) -> dict:
    return _read_json(_state_file(repo))


def _worktree_tree_hash(repo: pathlib.Path) -> str:
    with tempfile.TemporaryDirectory(prefix="dfs-test-index-") as tmp:
        env = _isolated_git_env()
        env["GIT_INDEX_FILE"] = str(pathlib.Path(tmp) / "index")
        assert subprocess.run(["git", "-C", str(repo), "add", "-A"], env=env, capture_output=True).returncode == 0
        written = subprocess.run(
            ["git", "-C", str(repo), "write-tree"], env=env, capture_output=True, text=True, check=False,
        )
        assert written.returncode == 0, written.stderr
        return written.stdout.strip()


def _normalized_state(repo: pathlib.Path) -> dict:
    state = _read_state(repo)
    state["verified_at"] = "<timestamp>"
    return state


def _block_lines(err: str) -> list[str]:
    return [line for line in err.splitlines() if line.strip() and not line.startswith("[RUN] ")]


def _assert_two_line_block(rc: int, out: str, err: str) -> list[str]:
    assert rc == 1, (rc, out, err)
    lines = _block_lines(err)
    assert len(lines) == 2, lines
    assert lines[0].startswith("[BLOCK] ") and lines[1].startswith("[NEXT] "), lines
    return lines


def _parallel(func, items):
    with ThreadPoolExecutor(max_workers=min(2, max(1, len(items)))) as pool:
        return [future.result() for future in [pool.submit(func, item) for item in items]]


PYTEST_COLLECT = "tests/test_a.py::test_a\ntests/test_b.py::test_b\n2 tests collected\n"


def _pytest_resume_files(stub_path: pathlib.Path, extra: str) -> dict[str, str]:
    config = "[tests]\n" + f"command = {_toml_array([str(stub_path), '-q'])}\n" + "resume = true\n" + extra
    return {
        "pytest.ini": "[pytest]\n",
        "tests/test_a.py": "def test_a():\n    assert True\n",
        "tests/test_b.py": "def test_b():\n    assert True\n",
        "app.py": "VALUE = 1\n",
        ".dfs.toml": config,
    }


def _pytest_first_timeout(item) -> tuple[str, tuple[int, str, str], pathlib.Path]:
    call, cli, repo, env = item
    result = call(cli, ["-C", str(repo), "run"], env_extra=env)
    return cli, result, repo


def _pytest_resume_retry(item) -> tuple[str, pathlib.Path, tuple[int, str, str], str]:
    call, cli, repo, env = item
    result = call(cli, ["-C", str(repo), "run"], env_extra=env)
    return cli, repo, result, _worktree_tree_hash(repo)


def _assert_go_rechecks_legacy_progress(
    cli: str, repo: pathlib.Path, result: tuple[int, str, str], tree: str
) -> dict:
    rc, out, err = result
    assert cli == "go"
    assert rc == 0, (cli, out, err)
    assert "resume: skipping" not in err, (cli, err)
    assert "[RUN] shard passed: tests/test_a.py (1/2)" in err, (cli, err)
    assert "[RUN] shard passed: tests/test_b.py (2/2)" in err, (cli, err)
    assert "== pytest shard tests/test_a.py ==" in out, (cli, out)
    assert "== pytest shard tests/test_b.py ==" in out, (cli, out)
    assert f"verified: all @ tree {tree[:10]}" in out, (cli, out)
    assert not _progress_file(repo).exists(), cli
    return _normalized_state(repo)


def _assert_py_skips_go_progress(
    cli: str, repo: pathlib.Path, result: tuple[int, str, str], tree: str
) -> dict:
    rc, out, err = result
    assert cli == "py"
    assert rc == 0, (cli, out, err)
    assert "[RUN] resume: skipping 1/2 completed shard(s): tests/test_a.py" in err, (cli, err)
    assert "[RUN] shard passed: tests/test_b.py (2/2)" in err, (cli, err)
    assert "== pytest shard tests/test_b.py ==" in out, (cli, out)
    assert "== pytest shard tests/test_a.py ==" not in out, (cli, out)
    assert f"verified: all @ tree {tree[:10]}" in out, (cli, out)
    assert not _progress_file(repo).exists(), cli
    return _normalized_state(repo)


def test_pytest_resume_soft_timeout_and_cross_cli_resume(call, pytest_stub, tmp_path: pathlib.Path) -> None:
    repo_a = _seed_repo(tmp_path, "resume-py-first", _pytest_resume_files(pytest_stub, "run_timeout_s = 2\n"))
    repo_b = _seed_repo(tmp_path, "resume-go-first", _pytest_resume_files(pytest_stub, "run_timeout_s = 2\n"))
    slow_env = {"DFS_ENGINE_STUB_COLLECT_OUTPUT": PYTEST_COLLECT, "DFS_ENGINE_STUB_SLEEP": "15s",
                "DFS_ENGINE_STUB_SLEEP_MATCH": "tests/test_b.py"}
    first = _parallel(
        _pytest_first_timeout,
        [(call, "py", repo_a, slow_env), (call, "go", repo_b, dict(slow_env))],
    )
    for cli, (rc, out, err), repo in first:
        lines = _assert_two_line_block(rc, out, err)
        assert lines == [
            "[BLOCK] run: soft timeout after 2s — 1/2 shard(s) completed.",
            "[NEXT] re-run `dfs-cli run` to resume the 1 remaining shard(s); "
            "raise `[tests].run_timeout_s` or split large shards.",
        ], (cli, lines)
        assert "[RUN] shard passed: tests/test_a.py (1/2)" in err, (cli, err)
        assert "[RUN] completed shards (1/2): tests/test_a.py" in err, (cli, err)
        assert "[RUN] pending shards (1): tests/test_b.py" in err, (cli, err)
        assert not _state_file(repo).exists(), cli
        progress = _read_json(_progress_file(repo))
        assert progress["schema_version"] == "1"
        assert progress["completed"] == ["tests/test_a.py"]
        assert progress["command"] == [str(pytest_stub), "-q"]
        assert progress["tree_hash"] == _worktree_tree_hash(repo)
        if cli == "go":
            assert progress["evidence"] == {"tests/test_a.py": 1}, (cli, progress)
        else:
            assert "evidence" not in progress, (cli, progress)

    fast_env = {"DFS_ENGINE_STUB_COLLECT_OUTPUT": PYTEST_COLLECT}
    retried = _parallel(
        _pytest_resume_retry,
        [(call, "go", repo_a, dict(fast_env)), (call, "py", repo_b, dict(fast_env))],
    )
    by_cli = {cli: (repo, result, tree) for cli, repo, result, tree in retried}
    repo_go, result_go, tree_go = by_cli["go"]
    repo_py, result_py, tree_py = by_cli["py"]
    states = {
        "go": _assert_go_rechecks_legacy_progress("go", repo_go, result_go, tree_go),
        "py": _assert_py_skips_go_progress("py", repo_py, result_py, tree_py),
    }
    assert states["py"] == states["go"]


def _pytest_failure_sequence(item) -> tuple[str, list[list[str]], dict]:
    call, cli, repo = item
    collect = {"DFS_ENGINE_STUB_COLLECT_OUTPUT": PYTEST_COLLECT}
    fail = {**collect, "DFS_ENGINE_STUB_EXIT": "1", "DFS_ENGINE_STUB_EXIT_MATCH": "tests/test_b.py"}
    first = call(cli, ["-C", str(repo), "run"], env_extra=fail)
    lines = _assert_two_line_block(*first)
    assert lines == [
        "[BLOCK] run: test shard(s) failed: tests/test_b.py (exit 1).",
        "[NEXT] fix the failure above, then re-run `dfs-cli run`.",
    ], (cli, lines)
    assert "[RUN] shard passed: tests/test_a.py (1/2)" in first[2], (cli, first[2])
    progress = _read_json(_progress_file(repo))
    assert progress["completed"] == ["tests/test_a.py"], cli
    assert not _state_file(repo).exists(), cli

    second = call(cli, ["-C", str(repo), "run"], env_extra=collect)
    assert second[0] == 0, (cli, second)
    assert "resume: skipping 1/2" in second[2] and "shard passed: tests/test_b.py (2/2)" in second[2], (cli, second[2])
    assert "verified: all @ tree " in second[1], (cli, second[1])
    assert not _progress_file(repo).exists(), cli

    third = call(cli, ["-C", str(repo), "run"], env_extra=fail)
    _assert_two_line_block(*third)
    _write(repo / "app.py", "VALUE = 2\n")
    fourth = call(cli, ["-C", str(repo), "run"], env_extra=collect)
    assert fourth[0] == 0, (cli, fourth)
    assert "resume: skipping" not in fourth[2], (cli, fourth[2])
    assert "shard passed: tests/test_a.py (1/2)" in fourth[2], (cli, fourth[2])
    assert "shard passed: tests/test_b.py (2/2)" in fourth[2], (cli, fourth[2])
    tree = _worktree_tree_hash(repo)
    assert f"verified: all @ tree {tree[:10]}" in fourth[1], (cli, fourth[1])
    assert not _progress_file(repo).exists(), cli
    return cli, [lines, _block_lines(third[2])], _normalized_state(repo)


def test_pytest_resume_keeps_failure_progress_and_invalidates_tree_change(call, pytest_stub, tmp_path: pathlib.Path) -> None:
    repo_py = _seed_repo(tmp_path, "resume-fail-py", _pytest_resume_files(pytest_stub, ""))
    repo_go = _seed_repo(tmp_path, "resume-fail-go", _pytest_resume_files(pytest_stub, ""))
    results = _parallel(_pytest_failure_sequence, [(call, "py", repo_py), (call, "go", repo_go)])
    by_cli = {cli: (blocks, state) for cli, blocks, state in results}
    assert by_cli["py"][0] == by_cli["go"][0]
    assert by_cli["py"][1] == by_cli["go"][1]


def _go_nested_files() -> dict[str, str]:
    bridge = (
        "package bridge\n\n"
        "import (\n\"os\"\n\"testing\"\n)\n\n"
        "func TestBridge(t *testing.T) {\n"
        "\tif os.Getenv(\"FAIL_BRIDGE\") != \"\" {\n\t\tt.Fatal(\"bridge failed\")\n\t}\n"
        "}\n"
    )
    config = (
        "[tests]\n"
        + f"command = {_toml_array(['go', 'test', '-count=1', './...'])}\n"
        + "resume = true\n"
    )
    return {
        "go.mod": "module example.com/demo\n\ngo 1.22\n",
        "main_test.go": 'package demo\n\nimport "testing"\n\nfunc TestRoot(t *testing.T) {}\n',
        "untested/untested.go": "package untested\n",
        "desktop/go.mod": "module example.com/demo/desktop\n\ngo 1.22\n",
        "desktop/bridge/bridge_test.go": bridge,
        ".dfs.toml": config,
    }


def _run_repo_cli(item) -> tuple[str, tuple[int, str, str]]:
    call, cli, repo, env = item
    return cli, call(cli, ["-C", str(repo), "run"], env_extra=env)


def test_go_nested_module_resume_parity(call, tmp_path: pathlib.Path) -> None:
    repo_py = _seed_repo(tmp_path, "go-resume-py", _go_nested_files())
    repo_go = _seed_repo(tmp_path, "go-resume-go", _go_nested_files())
    first = _parallel(
        _run_repo_cli,
        [(call, "py", repo_py, {"FAIL_BRIDGE": "1"}), (call, "go", repo_go, {"FAIL_BRIDGE": "1"})],
    )
    for cli, (rc, out, err) in first:
        lines = _assert_two_line_block(rc, out, err)
        assert lines == [
            "[BLOCK] run: test shard(s) failed: example.com/demo/desktop/bridge (exit 1).",
            "[NEXT] fix the failure above, then re-run `dfs-cli run`.",
        ], (cli, lines)
        assert "[RUN] shard passed: example.com/demo (1/2)" in err, (cli, err)
        assert "== go package example.com/demo/desktop/bridge ==" in out, (cli, out)
        repo = repo_py if cli == "py" else repo_go
        progress = _read_json(_progress_file(repo))
        assert progress["completed"] == ["example.com/demo"]
        if cli == "go":
            assert progress["evidence"] == {"example.com/demo": 1}, (cli, progress)
        else:
            assert "evidence" not in progress, (cli, progress)
        assert not _state_file(repo).exists()

    second = _parallel(
        _run_repo_cli,
        [(call, "py", repo_py, {}), (call, "go", repo_go, {})],
    )
    states = {}
    for cli, (rc, out, err) in second:
        assert rc == 0, (cli, out, err)
        assert "[RUN] resume: skipping 1/2 completed shard(s): example.com/demo" in err, (cli, err)
        assert "[RUN] shard passed: example.com/demo/desktop/bridge (2/2)" in err, (cli, err)
        assert "== go package example.com/demo/desktop/bridge ==" in out, (cli, out)
        assert "verified: all @ tree " in out, (cli, out)
        repo = repo_py if cli == "py" else repo_go
        assert not _progress_file(repo).exists()
        states[cli] = _normalized_state(repo)
    assert states["py"] == states["go"]


REAL_PYTEST_CMD = [sys.executable, "-B", "-m", "pytest", "-q"]
SKIP_TEST = "import pytest\n\n\n@pytest.mark.skip\ndef test_later():\n    assert True\n"
PASS_TEST = "def test_ok():\n    assert True\n"


def _real_pytest_files(tests: dict[str, str]) -> dict[str, str]:
    config = (
        "[tests]\n"
        + f"command = {_toml_array(REAL_PYTEST_CMD)}\n"
        + "resume = true\n"
    )
    files = {
        ".gitignore": ".pytest_cache/\n__pycache__/\n",
        "pytest.ini": "[pytest]\n",
        "app.py": "VALUE = 1\n",
        ".dfs.toml": config,
    }
    files.update(tests)
    return files


def _seed_legacy_progress(repo: pathlib.Path, completed: list[str]) -> None:
    payload = {
        "schema_version": "1",
        "tree_hash": _worktree_tree_hash(repo),
        "command": REAL_PYTEST_CMD,
        "completed": completed,
    }
    _write(_progress_file(repo), json.dumps(payload, indent=2) + "\n")


def test_go_resume_skipped_only_blocks_both_runs_and_stop_gate(
    call, tmp_path: pathlib.Path
) -> None:
    files = _real_pytest_files({"tests/test_sample.py": SKIP_TEST})
    repo = _seed_repo(tmp_path, "go-skip-p0", files)
    _write(repo / "app.py", "VALUE = 2\n")
    for _attempt in range(2):
        rc, out, err = call("go", ["-C", str(repo), "run"])
        lines = _assert_two_line_block(rc, out, err)
        assert lines == [
            "[BLOCK] run: zero test cases executed — every collected test was skipped/deselected.",
            "[NEXT] point the target at real tests; an empty run is not a pass.",
        ]
        assert "shard passed" not in err and "resume: skipping" not in err
        assert "== pytest shard tests/test_sample.py ==" in out
        assert not _progress_file(repo).exists() and not _state_file(repo).exists()
    stop = call("go", ["-C", str(repo), "check", "--mode", "stop"])
    assert stop[0] == 1 and "[BLOCK] " in stop[2] and "[NEXT] " in stop[2], stop
    _write(repo / "tests" / "test_sample.py", PASS_TEST)
    assert git(repo, "add", "tests/test_sample.py").returncode == 0
    assert git(
        repo, "-c", "user.name=Test User", "-c", "user.email=test@example.invalid",
        "commit", "-q", "-m", "chore: make sample test pass",
    ).returncode == 0
    ok = call("go", ["-C", str(repo), "run"])
    assert ok[0] == 0 and "verified: all @ tree " in ok[1], ok
    assert call("go", ["-C", str(repo), "check", "--mode", "stop"])[0] == 0


def test_go_resume_legacy_skipped_progress_is_rechecked_once(
    call, tmp_path: pathlib.Path
) -> None:
    files = _real_pytest_files({"tests/test_sample.py": SKIP_TEST})
    repo = _seed_repo(tmp_path, "go-legacy-skip", files)
    _seed_legacy_progress(repo, ["tests/test_sample.py"])
    for _attempt in range(2):
        rc, out, err = call("go", ["-C", str(repo), "run"])
        lines = _assert_two_line_block(rc, out, err)
        assert lines[0] == (
            "[BLOCK] run: zero test cases executed — every collected test was skipped/deselected."
        )
        assert "resume: skipping" not in err and "shard passed" not in err
        assert "== pytest shard tests/test_sample.py ==" in out
        assert not _progress_file(repo).exists() and not _state_file(repo).exists()


def test_go_resume_mixed_skipped_shard_signs_with_positive_evidence(
    call, tmp_path: pathlib.Path
) -> None:
    files = _real_pytest_files({
        "tests/test_pass.py": PASS_TEST,
        "tests/test_skip.py": SKIP_TEST,
    })
    repo = _seed_repo(tmp_path, "go-mixed", files)
    _write(repo / "app.py", "VALUE = 2\n")
    rc, out, err = call("go", ["-C", str(repo), "run"])
    assert rc == 0 and "verified: all @ tree " in out, (rc, out, err)
    assert "[RUN] shard passed: tests/test_pass.py" in err
    assert "shard passed: tests/test_skip.py" not in err
    assert "resume: skipping" not in err
    assert not _progress_file(repo).exists()
    state = _read_state(repo)
    assert state["target"] == "all" and state["tree_hash"] == _worktree_tree_hash(repo)
    assert call("go", ["-C", str(repo), "check", "--mode", "stop"])[0] == 0


def _reuse_go_files(extra_test: str = "") -> dict[str, str]:
    main_test = (
        "package reuse\n\n"
        "import (\n\"os\"\n\"testing\"\n)\n\n"
        "func TestExample(t *testing.T) {\n"
        "\tif os.Getenv(\"FAIL_TEST\") != \"\" {\n\t\tt.Fatal(\"boom\")\n\t}\n"
        "}\n"
    ) + extra_test
    config = (
        "[tests]\n"
        + f"command = {_toml_array(['go', 'test', './...'])}\n"
        + "reuse_full = true\n"
    )
    return {
        "go.mod": "module example.com/reuse\n\ngo 1.22\n",
        "main.go": "package reuse\n\nconst Value = 1\n",
        "main_test.go": main_test,
        ".dfs.toml": config,
    }


def _reuse_first_run(call, cli: str, repo: pathlib.Path, args: list[str]) -> tuple[str, dict]:
    first = call(cli, args)
    assert first[0] == 0 and "verified: all @ tree " in first[1], (cli, first)
    tree = _worktree_tree_hash(repo)
    assert f"verified: all @ tree {tree[:10]}" in first[1], (cli, first[1])
    cache = _last_pass_file(repo)
    assert cache.is_file(), cli
    payload = _read_json(cache)
    assert payload["schema"] == 1 and payload["tree"] == tree, (cli, payload)
    assert len(payload["fingerprint"]) == 64, cli
    assert payload["verified_at"] == _read_state(repo)["verified_at"], cli
    return tree, payload


def _reuse_hit_fresh_targeted(call, cli: str, repo: pathlib.Path, args: list[str], tree: str) -> bytes:
    state_bytes = _state_file(repo).read_bytes()
    cache = _last_pass_file(repo)
    cache_bytes = cache.read_bytes()
    hit = call(cli, args)
    assert hit == (0, f"reused: all @ tree {tree[:10]} (not rerun)\n", ""), (cli, hit)
    assert _state_file(repo).read_bytes() == state_bytes, cli

    targeted = call(cli, [*args, "."])
    assert targeted[0] == 0, (cli, targeted)
    assert "targeted pass (no stop-gate receipt): . @ tree " in targeted[1], (cli, targeted)
    assert "reused:" not in targeted[1], (cli, targeted)
    assert cache.read_bytes() == cache_bytes and _state_file(repo).read_bytes() == state_bytes, cli

    fresh = call(cli, [*args, "--fresh"])
    assert fresh[0] == 0 and "verified: all @ tree " in fresh[1] and "reused:" not in fresh[1], (cli, fresh)
    assert cache.is_file() and _state_file(repo).exists(), cli
    return cache_bytes


def _reuse_env_and_worktree(
    call, cli: str, repo: pathlib.Path, args: list[str], tree: str, payload: dict
) -> dict:
    cache = _last_pass_file(repo)
    env_changed = call(cli, args, env_extra={"DFS_REUSE_PROBE": "changed"})
    assert env_changed[0] == 0 and "verified: all @ tree " in env_changed[1], (cli, env_changed)
    assert "reused:" not in env_changed[1], (cli, env_changed[1])
    assert _read_json(cache)["fingerprint"] != payload["fingerprint"], cli

    _write(repo / "main.go", "package reuse\n\nconst Value = 2\n")
    new_tree = _worktree_tree_hash(repo)
    changed = call(cli, args, env_extra={"DFS_REUSE_PROBE": "changed"})
    assert changed[0] == 0 and f"verified: all @ tree {new_tree[:10]}" in changed[1], (cli, changed)
    assert "reused:" not in changed[1], (cli, changed[1])
    changed_state_bytes = _state_file(repo).read_bytes()
    changed_hit = call(cli, args, env_extra={"DFS_REUSE_PROBE": "changed"})
    assert changed_hit == (0, f"reused: all @ tree {new_tree[:10]} (not rerun)\n", ""), (cli, changed_hit)
    assert _state_file(repo).read_bytes() == changed_state_bytes, cli

    cache_before_ci = cache.read_bytes()
    ci_run = call(cli, args, env_extra={"DFS_REUSE_PROBE": "changed", "CI": "true"})
    assert ci_run[0] == 0 and f"verified: all @ tree {new_tree[:10]}" in ci_run[1], (cli, ci_run)
    assert "reused:" not in ci_run[1], (cli, ci_run[1])
    assert cache.read_bytes() == cache_before_ci, cli
    return _normalized_state(repo)


def _reuse_sequence(item) -> tuple[str, dict]:
    call, cli, repo = item
    args = ["-C", str(repo), "run"]
    tree, payload = _reuse_first_run(call, cli, repo, args)
    _reuse_hit_fresh_targeted(call, cli, repo, args, tree)
    state = _reuse_env_and_worktree(call, cli, repo, args, tree, payload)
    return cli, state


def test_go_reuse_full_hit_fresh_and_invalidation(fake_call, tmp_path: pathlib.Path) -> None:
    repo_py = _seed_repo(tmp_path, "reuse-seq-py", _reuse_go_files())
    repo_go = _seed_repo(tmp_path, "reuse-seq-go", _reuse_go_files())
    results = _parallel(_reuse_sequence, [(fake_call, "py", repo_py), (fake_call, "go", repo_go)])
    states = {cli: state for cli, state in results}
    assert states["py"] == states["go"]


def _reuse_failure_sequence(item) -> tuple[str, list[str]]:
    call, cli, repo = item
    args = ["-C", str(repo), "run"]
    first = call(cli, args)
    assert first[0] == 0 and "verified: all @ tree " in first[1], (cli, first)
    cache = _last_pass_file(repo)
    assert cache.is_file(), cli

    failed = call(cli, [*args, "--fresh"], env_extra={"FAIL_TEST": "1"})
    lines = _assert_two_line_block(*failed)
    assert "[BLOCK] run: `go test -v -count=1 ./...` exited 1." in lines[0], (cli, lines)
    assert lines[1] == "[NEXT] fix the failure above, then re-run `dfs-cli run`.", (cli, lines)
    assert not cache.exists(), cli
    state = _read_state(repo)
    assert state.get("tree_hash", "") == "" and state.get("target", "") == "", (cli, state)
    assert "verified:" not in failed[1], cli

    recovered = call(cli, args)
    assert recovered[0] == 0 and "verified: all @ tree " in recovered[1], (cli, recovered)
    assert "reused:" not in recovered[1], (cli, recovered[1])
    assert cache.is_file(), cli
    reused = call(cli, args)
    tree = _worktree_tree_hash(repo)
    assert reused == (0, f"reused: all @ tree {tree[:10]} (not rerun)\n", ""), (cli, reused)
    return cli, lines


def test_go_reuse_failure_revokes_previous_cache_and_receipt(fake_call, tmp_path: pathlib.Path) -> None:
    repo_py = _seed_repo(tmp_path, "reuse-fail-py", _reuse_go_files())
    repo_go = _seed_repo(tmp_path, "reuse-fail-go", _reuse_go_files())
    results = _parallel(_reuse_failure_sequence, [(fake_call, "py", repo_py), (fake_call, "go", repo_go)])
    by_cli = {cli: lines for cli, lines in results}
    assert by_cli["py"] == by_cli["go"]


def _fresh_usage_case(item) -> tuple[str, list[str], list[str]]:
    call, repo, args, cli = item
    rc, out, err = call(cli, ["-C", str(repo), *args])
    return cli, args, _assert_two_line_block(rc, out, err)


def _soft_timeout_case(item) -> tuple[str, list[str], str]:
    call, cli, repo = item
    rc, out, err = call(cli, ["-C", str(repo), "run"])
    lines = _assert_two_line_block(rc, out, err)
    assert "soft timeout after 1s" in lines[0] and "run_timeout_s" in lines[1], (cli, lines)
    assert "verified:" not in out, cli
    return cli, lines, out


def _noisy_output_case(item) -> tuple[str, list[str], str]:
    call, cli, repo = item
    rc, out, err = call(cli, ["-C", str(repo), "run"])
    lines = _assert_two_line_block(rc, out, err)
    assert "exited 2" in lines[0], (cli, lines)
    assert "... (" in out and "earlier line(s) omitted)" in out, (cli, out)
    return cli, lines, out


def test_fresh_usage_and_soft_timeout_output_contract(call, pytest_stub, tmp_path: pathlib.Path) -> None:
    config = "[tests]\n" + f"command = {_toml_array([str(pytest_stub), '-q'])}\n"
    repo = _seed_repo(
        tmp_path,
        "fresh-usage",
        {"pytest.ini": "[pytest]\n", "tests/test_x.py": "def test_x():\n    assert True\n", ".dfs.toml": config},
    )
    usage_cases = [
        ["run", "--fresh", "tests/test_x.py"],
        ["run", "--fresh", "--acceptance"],
        ["run", "--fresh", "--discover"],
    ]
    items = [(call, repo, args, cli) for args in usage_cases for cli in ("py", "go")]
    for cli, args, lines in _parallel(_fresh_usage_case, items):
        assert lines == [
            "[BLOCK] bad usage: --fresh requires a bare run without target, --acceptance or --discover",
            "[NEXT] run `dfs-cli --help`; commands are run / check / handoff / install.",
        ], (cli, args, lines)
    for cli in ("py", "go"):
        rc, out, err = call(cli, ["-C", str(repo), "run", "--fresh"])
        assert rc == 0 and "verified: all @ tree " in out, (cli, out, err)

    slow = _write(tmp_path / "slow.py", "import time\nprint('partial-work', flush=True)\ntime.sleep(10)\n")
    timeout_repo = _seed_repo(
        tmp_path,
        "soft-timeout",
        {".dfs.toml": "[tests]\n" + f"command = {_toml_array([sys.executable, str(slow)])}\nrun_timeout_s = 1\n"},
    )
    timeout_results = _parallel(
        _soft_timeout_case,
        [(call, "py", timeout_repo), (call, "go", timeout_repo)],
    )
    assert timeout_results[0][1] == timeout_results[1][1]
    assert all("partial-work" in out for _, _, out in timeout_results)
    assert not _state_file(timeout_repo).exists()

    noisy = _write(
        tmp_path / "noisy.py",
        "import sys\nfor i in range(1, 101):\n    print(f'line-{i:03d}')\nsys.exit(2)\n",
    )
    noisy_repo = _seed_repo(
        tmp_path,
        "output-budget",
        {".dfs.toml": "[tests]\n" + f"command = {_toml_array([sys.executable, str(noisy)])}\n"},
    )
    noisy_results = _parallel(_noisy_output_case, [(call, "py", noisy_repo), (call, "go", noisy_repo)])
    assert noisy_results[0][1] == noisy_results[1][1]
    for cli, _, out in noisy_results:
        assert "line-100" in out and "line-001" not in out, (cli, out)
        assert "verified:" not in out, cli
    assert not _state_file(noisy_repo).exists()


def test_go_resume_unwritable_progress_reports_degradation(call, pytest_stub, tmp_path: pathlib.Path) -> None:
    repo = _seed_repo(tmp_path, "go-unwritable-progress", _pytest_resume_files(pytest_stub, "run_timeout_s = 3\n"))
    progress_dir = _progress_file(repo)
    progress_dir.mkdir(parents=True)
    (progress_dir / "keep").write_text("x", encoding="utf-8")
    slow_env = {"DFS_ENGINE_STUB_COLLECT_OUTPUT": PYTEST_COLLECT, "DFS_ENGINE_STUB_SLEEP": "15s",
                "DFS_ENGINE_STUB_SLEEP_MATCH": "tests/test_b.py"}
    rc, out, err = call("go", ["-C", str(repo), "run"], env_extra=slow_env)
    lines = _assert_two_line_block(rc, out, err)
    assert lines[0].startswith(
        "[BLOCK] run: soft timeout after 3s — 1/2 shard(s) completed. Resume progress could not be saved — "
    ), lines
    assert "saved progress could not be confirmed" in lines[1] and "recheck" in lines[1], lines
    assert "resume the 1 remaining" not in lines[1], lines
    assert "[RUN] shard passed: tests/test_a.py (1/2)" in err, err
    block_at = err.index("[BLOCK] ")
    assert err.index("[RUN] resume progress could not be read — ") > block_at, err
    assert err.index("[RUN] resume progress save failed — ") > block_at, err
    assert err.index("[RUN] resume: executed 1/2 shard(s): tests/test_a.py") > block_at, err
    assert "saved progress could not be confirmed" in err, err
    assert not _state_file(repo).exists()
    assert progress_dir.is_dir() and (progress_dir / "keep").is_file()

    rc, out, err = call("go", ["-C", str(repo), "run"], env_extra={"DFS_ENGINE_STUB_COLLECT_OUTPUT": PYTEST_COLLECT})
    assert rc == 0 and "verified: all @ tree " in out, (rc, out, err)
    assert "[RUN] resume progress save failed — " in err, err
    assert "[RUN] resume progress cleanup failed — " in err, err
    state = _read_state(repo)
    assert state["target"] == "all" and state["tree_hash"] == _worktree_tree_hash(repo)
    assert progress_dir.is_dir() and (progress_dir / "keep").is_file()
