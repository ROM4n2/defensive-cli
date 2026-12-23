"""PR5 contract tests: Go `check --mode pre-commit|ci` audit surfaces.

Each scenario builds an independent Git repository and runs the frozen v4.5.0 oracle or
the built Go candidate serially. The oracle is loaded from its isolated environment; the
checkout `src/` is never imported. Structure outputs are compared line-for-line with the
oracle; Python syntax diagnostics are compared by code, location and blocking outcome.
"""
from __future__ import annotations

import contextlib
import ctypes
import hashlib
import json
import os
import pathlib
import shutil
import subprocess
import sys
import tarfile

import pytest

from conftest import _isolated_git_env, git, init_git_repo

ROOT = pathlib.Path(__file__).resolve().parents[1]
GO_DIR = ROOT / "go"
ORACLE_VERSION = "4.5.0"
ORACLE_WHEEL_SHA256 = "59200a83df37ce36d2647b41ddeef312118b62e55906e7c8ff265b346f3ec2fc"

SECRET = "sk-" + "A" * 28
HOST_PATH = "D:/" + "Code/legacy/file.py"
PKM = "coding-" + "vault-search"


# ---------------------------------------------------------------------------
# Binary / oracle fixtures
# ---------------------------------------------------------------------------


def _write(path: pathlib.Path, text: str) -> pathlib.Path:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(text, encoding="utf-8", newline="\n")
    return path


def _write_bytes(path: pathlib.Path, data: bytes) -> pathlib.Path:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(data)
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
    assert lines[0] == ORACLE_VERSION, f"oracle version is {lines[0]!r}"
    module = pathlib.Path(lines[1]).resolve()
    prefix = pathlib.Path(lines[2]).resolve()
    assert prefix in module.parents and ROOT / "src" not in module.parents, module
    return py


def _build_oracle(tmp_path_factory: pytest.TempPathFactory) -> pathlib.Path:
    wheel = ROOT / ".dfs" / "oracle" / "wheel" / f"dfs_cli-{ORACLE_VERSION}-py3-none-any.whl"
    base = tmp_path_factory.mktemp("oracle-check")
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
    out_dir = tmp_path_factory.mktemp("check-cli")
    binary = out_dir / ("dfs-cli.exe" if os.name == "nt" else "dfs-cli")
    env = os.environ.copy()
    env["CGO_ENABLED"] = "0"
    env.pop("GOOS", None)
    env.pop("GOARCH", None)
    proc = subprocess.run(
        ["go", "-C", str(GO_DIR), "build", "-o", str(binary), "./cmd/dfs-cli"],
        env=env,
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
        check=False,
    )
    assert proc.returncode == 0, f"go build failed:\n{proc.stdout}\n{proc.stderr}"
    return binary


@pytest.fixture(scope="session")
def clis(oracle_python: pathlib.Path, go_binary: pathlib.Path) -> dict[str, list[str]]:
    return {"py": [str(oracle_python), "-m", "dfs_cli"], "go": [str(go_binary)]}


@pytest.fixture
def call(clis: dict[str, list[str]], tmp_path: pathlib.Path):
    base = _strip_pythonpath(_isolated_git_env())
    base["GIT_CONFIG_GLOBAL"] = os.devnull
    base["PYTHONDONTWRITEBYTECODE"] = "1"

    def _call(kind: str, args: list[str], *, cwd: pathlib.Path | None = None):
        proc = subprocess.run(
            [*clis[kind], *args],
            cwd=str(cwd or tmp_path),
            env=base,
            capture_output=True,
            text=True,
            encoding="utf-8",
            errors="replace",
            check=False,
        )
        return proc.returncode, proc.stdout, proc.stderr

    return _call


# ---------------------------------------------------------------------------
# Repository helpers
# ---------------------------------------------------------------------------


def _commit(repo: pathlib.Path, message: str = "chore: fixture") -> None:
    assert git(repo, "add", "-A").returncode == 0
    result = git(repo, "commit", "-q", "-m", message)
    assert result.returncode == 0, result.stderr


def _repo(tmp_path: pathlib.Path, name: str, files: dict[str, str] | None = None) -> pathlib.Path:
    repo = init_git_repo(tmp_path / name)
    for rel, content in (files or {}).items():
        _write(repo / rel, content)
    if files:
        _commit(repo)
    return repo


def _pair(repo: pathlib.Path, tmp_path: pathlib.Path, name: str) -> tuple[pathlib.Path, pathlib.Path]:
    left = tmp_path / f"{name}-oracle"
    right = tmp_path / f"{name}-go"
    shutil.copytree(repo, left)
    shutil.copytree(repo, right)
    return left, right


def _same_check(
    call, tmp_path: pathlib.Path, template: pathlib.Path, args: list[str], name: str
) -> tuple[int, str, str]:
    oracle_repo, go_repo = _pair(template, tmp_path, name)
    left = call("py", ["-C", str(oracle_repo), *args])
    right = call("go", ["-C", str(go_repo), *args])
    assert left == right, f"oracle={left!r}\ngo={right!r}"
    return left


@contextlib.contextmanager
def _unreadable(path: pathlib.Path):
    """Hold an exclusive Windows handle or drop POSIX read permission on a file."""
    if os.name == "nt":
        kernel32 = ctypes.WinDLL("kernel32", use_last_error=True)
        kernel32.CreateFileW.restype = ctypes.c_void_p
        kernel32.CreateFileW.argtypes = [
            ctypes.c_wchar_p,
            ctypes.c_uint32,
            ctypes.c_uint32,
            ctypes.c_void_p,
            ctypes.c_uint32,
            ctypes.c_uint32,
            ctypes.c_void_p,
        ]
        kernel32.CloseHandle.argtypes = [ctypes.c_void_p]
        handle = kernel32.CreateFileW(str(path), 0x80000000, 0, None, 3, 0x80, None)
        if handle in (None, ctypes.c_void_p(-1).value):
            raise OSError(ctypes.get_last_error(), f"cannot lock {path}")
        try:
            yield
        finally:
            kernel32.CloseHandle(ctypes.c_void_p(handle))
    else:
        if hasattr(os, "geteuid") and os.geteuid() == 0:
            pytest.skip("root bypasses chmod 000")
        mode = path.stat().st_mode
        path.chmod(0)
        try:
            yield
        finally:
            path.chmod(mode)


# ---------------------------------------------------------------------------
# pre-commit
# ---------------------------------------------------------------------------


def test_pre_commit_clean_and_staged_vs_worktree_divergence(call, tmp_path: pathlib.Path) -> None:
    template = _repo(tmp_path, "precommit")

    rc, out, err = _same_check(call, tmp_path, template, ["check", "--mode", "pre-commit"], "clean")
    assert rc == 0, (out, err)
    assert err == ""
    assert out.endswith("[PASS] pre-commit: staged leak + hygiene + .dfs isolation clean.\n")

    _write(template / "notes.md", f"TOKEN = '{SECRET}'\n")
    assert git(template, "add", "notes.md").returncode == 0
    _write(template / "notes.md", "TOKEN = None\n")

    rc, out, err = _same_check(call, tmp_path, template, ["check", "--mode", "pre-commit"], "staged-secret")
    assert rc == 1
    assert "[LINE] notes.md:1: OpenAI/Anthropic key" in err
    assert "[BLOCK] pre-commit gate failed (see findings above)" in err
    assert "[NEXT] fix the findings, `git add` the fix, and commit again." in err
    assert "unsupported" not in (out + err) and "coverage gap" not in (out + err)
    assert SECRET not in (out + err)

    _write(template / "notes.md", "TOKEN = None\n")
    assert git(template, "add", "notes.md").returncode == 0
    _write(template / "notes.md", f"TOKEN = '{SECRET}'\n")

    rc, out, err = _same_check(call, tmp_path, template, ["check", "--mode", "pre-commit"], "worktree-only")
    assert rc == 0, (out, err)
    assert "[LINE]" not in err and "[PASS] pre-commit" in out


def test_pre_commit_hygiene_uses_staged_blob(call, tmp_path: pathlib.Path) -> None:
    template = _repo(tmp_path, "precommit-hygiene")
    conflict = "<" * 7 + " HEAD\nours\n" + "=" * 7 + "\ntheirs\n" + ">" * 7 + " branch\n"
    _write(template / "conflict.txt", conflict)
    assert git(template, "add", "conflict.txt").returncode == 0
    _write(template / "conflict.txt", "clean\n")

    rc, _, err = _same_check(call, tmp_path, template, ["check", "--mode", "pre-commit"], "staged-conflict")
    assert rc == 1
    assert "[CONFLICT] conflict.txt:1: unresolved merge conflict marker" in err

    _write(template / "conflict.txt", "clean\n")
    assert git(template, "add", "conflict.txt").returncode == 0
    _write(template / "conflict.txt", f"Legacy path: {HOST_PATH}\n")

    rc, out, err = _same_check(call, tmp_path, template, ["check", "--mode", "pre-commit"], "worktree-only-conflict")
    assert rc == 0, (out, err)
    assert "[CONFLICT]" not in err and "[ABS_PATH]" not in err


def test_pre_commit_isolation_and_only_compare_with_oracle(call, tmp_path: pathlib.Path) -> None:
    template = _repo(tmp_path, "precommit-isolation")
    _write(template / ".dfs" / "handoff.md", "private\n")

    rc, _, err = _same_check(call, tmp_path, template, ["check", "--mode", "pre-commit"], "isolation")
    assert rc == 1
    assert "[FAIL] isolation: .dfs/ is not git-ignored (add it to .git/info/exclude)" in err

    _write(template / ".git" / "info" / "exclude", ".dfs/\n")
    _write(template / "notes.md", "clean\n")
    assert git(template, "add", "notes.md").returncode == 0

    for step, name in (("leak", "only-leak"), ("hygiene", "only-hygiene")):
        rc, out, err = _same_check(
            call, tmp_path, template, ["check", "--mode", "pre-commit", "--only", step], name
        )
        assert rc == 0, (out, err)
        assert "[PASS] pre-commit" in out


def test_pre_commit_rejects_ci_only_step_explicitly(call, tmp_path: pathlib.Path) -> None:
    repo = _repo(tmp_path, "precommit-only-ci")
    _write(repo / "notes.md", "clean\n")
    assert git(repo, "add", "notes.md").returncode == 0
    rc, out, err = call("go", ["-C", str(repo), "check", "--mode", "pre-commit", "--only", "map-status"])
    assert rc == 1
    assert out == ""
    assert "[PASS]" not in out
    assert "map-status" in err and "--mode pre-commit" in err
    assert "[BLOCK] " in err and "[NEXT] " in err


def test_pre_commit_python_syntax_check_compares_with_oracle(
    call, tmp_path: pathlib.Path
) -> None:
    template = _repo(tmp_path, "precommit-python")
    _write(template / "app.py", "VALUE = 1\n")
    assert git(template, "add", "app.py").returncode == 0
    rc, out, err = _same_check(
        call, tmp_path, template, ["check", "--mode", "pre-commit"], "python-staged"
    )
    assert rc == 0, (out, err)
    assert "[PASS] pre-commit" in out

    broken = _repo(tmp_path, "precommit-python-broken")
    _write(broken / "app.py", "def broken(:\n    pass\n")
    assert git(broken, "add", "app.py").returncode == 0
    oracle_repo, go_repo = _pair(broken, tmp_path, "python-syntax")
    oracle = call("py", ["-C", str(oracle_repo), "check", "--mode", "pre-commit"])
    assert oracle[0] == 1
    rc, out, err = call("go", ["-C", str(go_repo), "check", "--mode", "pre-commit"])
    assert rc == 1
    assert "[SYNTAX] app.py:1:" in oracle[2]
    assert "[SYNTAX] app.py:1:" in err
    assert "[BLOCK] pre-commit gate failed (see findings above)" in err
    assert "[NEXT] fix the findings, `git add` the fix, and commit again." in err
    assert "[PASS] pre-commit" not in out


# ---------------------------------------------------------------------------
# CI / hygiene / leak / map-status orchestration
# ---------------------------------------------------------------------------


def test_ci_clean_and_full_audit_compare_with_oracle(call, tmp_path: pathlib.Path) -> None:
    clean = _repo(tmp_path, "ci-clean")
    rc, out, err = _same_check(call, tmp_path, clean, ["check", "--mode", "ci"], "ci-clean")
    assert rc == 0, (out, err)
    assert "[SKIP] structure: no Python modules found; native project tools must take over." in out
    assert "[SKIP] step: map-status (no .dfs/repo-map.md in this repository)" in out
    assert "[PASS] ci: hygiene, structure, map-status, leak clean." in out

    dirty = _repo(
        tmp_path,
        "ci-dirty",
        {
            "docs/a.md": f"Secret: {SECRET}\nLegacy: {HOST_PATH}\n",
            "settings.txt": f"KEY = '{SECRET}'\n",
        },
    )
    rc, out, err = _same_check(call, tmp_path, dirty, ["check", "--mode", "ci"], "ci-dirty")
    assert rc == 1
    assert "[BLOCK] ci gate failed: hygiene, leak" in err
    assert "[FAIL] step: hygiene" in err
    assert "[FAIL] step: leak(tree)" in err
    assert "[ABS_PATH] docs/a.md:2: hardcoded machine-local absolute path" in err
    assert "[LINE] settings.txt:1: OpenAI/Anthropic key" in err
    assert SECRET not in (out + err)
    assert "[PASS] ci:" not in out


def test_python_syntax_limits_match_oracle(call, tmp_path: pathlib.Path) -> None:
    files = {
        "parens.py": "(" * 201 + "1" + ")" * 201 + "\n",
        "indent.py": "".join(" " * i + "if x:\n" for i in range(100)) + " " * 100 + "pass\n",
        "decimal.py": "x=" + "7" * 4301 + "\n",
        "empty.py": "if True:\n # comment only\n",
    }
    template = _repo(tmp_path, "syntax-limits", files)
    oracle_repo, go_repo = _pair(template, tmp_path, "syntax-limits")
    args = ["check", "--mode", "ci", "--only", "hygiene"]
    oracle = call("py", ["-C", str(oracle_repo), *args])
    rc, out, err = call("go", ["-C", str(go_repo), *args])
    assert oracle[0] == rc == 1
    for location in ("parens.py:1:", "indent.py:101:", "decimal.py:1:", "empty.py:2:"):
        assert f"[SYNTAX] {location}" in oracle[2]
        assert f"[SYNTAX] {location}" in err
    assert "SYNTAX_UNAVAILABLE" not in (out + err)
    assert "[FAIL] step: hygiene" in err


def test_ci_python_project_audit_compares_with_oracle(call, tmp_path: pathlib.Path) -> None:
    template = _repo(tmp_path, "ci-python", {"app.py": "def add(a, b):\n    return a + b\n"})
    rc, out, err = _same_check(call, tmp_path, template, ["check", "--mode", "ci"], "ci-python")
    assert rc == 0, (out, err)
    assert "[PASS] structure: 1 module(s)" in out
    assert "[PASS] ci: hygiene, structure, map-status, leak clean." in out

    rc, out, err = _same_check(
        call,
        tmp_path,
        template,
        ["check", "--mode", "ci", "--only", "structure"],
        "ci-python-structure",
    )
    assert rc == 0, (out, err)
    assert "[PASS] ci: structure clean." in out


def test_structure_findings_compare_with_oracle(call, tmp_path: pathlib.Path) -> None:
    config = json.dumps({
        "max_fanout": 2, "max_function_lines": 4, "max_nesting": 1, "max_methods": 1,
        "max_dup_lines": 2, "require_test_for_src": 1, "max_dead_exports": 0,
    })
    template = _repo(
        tmp_path,
        "structure-findings",
        {
            "data/repo_structure.json": config,
            "src/a.py": (
                "X = 1\n\n"
                "def long(a):\n"
                "    if a:\n"
                "        for value in a:\n"
                "            if value:\n"
                "                pass\n"
                "    y = 1\n"
                "    z = 2\n"
                "    return y + z\n\n"
                "def stub():\n"
                "    pass\n\n"
                "def test_empty():\n"
                "    '''doc'''\n\n"
                "class Many:\n"
                "    def a(self): ...\n"
                "    def b(self):\n"
                "        raise NotImplementedError\n\n"
                "def unique_export():\n"
                "    return 1\n\n"
                "def dup_one(a, b):\n"
                "    x = a + 1\n"
                "    return x + b\n"
            ),
            "src/b.py": (
                "import src.a\n"
                + "# " + "TODO later\n"
                + "# " + "rest of the code is omitted\n\n"
                "def dup_two(x, y):\n"
                "    z = x + 1\n"
                "    return z + y\n\n"
                "def uses():\n"
                "    return src.a.unique_export()\n"
            ),
            "src/c.py": "from src import a\nfrom src import b\n",
            "tests/test_a.py": "def test_ok():\n    x = 1\n    assert x\n",
        },
    )
    rc, out, err = _same_check(
        call, tmp_path, template, ["check", "--mode", "ci", "--only", "structure"], "structure-findings"
    )
    assert rc == 1
    assert "[BLOCK] structure:" in err
    for tag in ("[FUNC_LEN]", "[NEST]", "[STUB]", "[VACUOUS_TEST]", "[CLASS]", "[DEAD]", "[DUP]", "[TEST_GAP]"):
        assert tag in err
    assert "[PASS] ci:" not in out


def test_structure_cycles_delta_and_baseline_compare_with_oracle(
    call, tmp_path: pathlib.Path
) -> None:
    template = _repo(
        tmp_path,
        "structure-cycles",
        {
            "pkg/__init__.py": "",
            "pkg/a.py": "from . import b\n",
            "pkg/b.py": "from . import a\n",
            "pkg/c.py": "import pkg.a\nimport pkg.b\n",
        },
    )
    rc, out, err = _same_check(
        call, tmp_path, template, ["check", "--mode", "ci", "--only", "structure"], "structure-cycles"
    )
    assert rc == 1
    assert "[CYCLE]" in err

    baseline_repo, go_repo = _pair(template, tmp_path, "structure-baseline-real")
    left = call("py", ["-C", str(baseline_repo), "check", "--emit-baseline", "--only", "structure"])
    right = call("go", ["-C", str(go_repo), "check", "--emit-baseline", "--only", "structure"])
    assert left == right, (left, right)
    assert right[0] == 0
    left_cfg = json.loads((baseline_repo / "data" / "repo_structure.json").read_text(encoding="utf-8"))
    right_cfg = json.loads((go_repo / "data" / "repo_structure.json").read_text(encoding="utf-8"))
    assert left_cfg == right_cfg
    assert right_cfg["allowed_cycle"] >= 1

    delta_template = _repo(
        tmp_path,
        "structure-delta-real",
        {
            "data/repo_structure.json": json.dumps({"max_function_lines": 3, "max_nesting": 1}),
            "app.py": "def old(a):\n    if a:\n        if a:\n            return 1\n    return 0\n",
        },
    )
    base_sha = git(delta_template, "rev-parse", "HEAD").stdout.strip()
    _write(
        delta_template / "app.py",
        "def old(a):\n    if a:\n        if a:\n            return 1\n    return 0\n\n"
        "def new_bad(a):\n    if a:\n        if a:\n            return 2\n    return 0\n",
    )
    _commit(delta_template, "feat: add structure finding")
    rc, out, err = _same_check(
        call,
        tmp_path,
        delta_template,
        ["check", "--mode", "ci", "--only", "structure", "--structure-base", base_sha],
        "structure-delta-real",
    )
    assert rc == 1
    assert "[FAIL] structure delta (" in err
    assert "[NEST]" in err and "[FUNC_LEN]" in err


def test_ci_only_step_selection_compares_with_oracle(call, tmp_path: pathlib.Path) -> None:
    template = _repo(tmp_path, "ci-only", {"notes.md": "clean\n"})
    for step in ("hygiene", "structure", "leak", "map-status"):
        rc, out, err = _same_check(
            call, tmp_path, template, ["check", "--mode", "ci", "--only", step], f"only-{step}"
        )
        assert rc == 0, (step, out, err)
        assert f"[PASS] ci: {step} clean." in out


def test_hygiene_ci_compares_with_oracle_on_parser_free_files(call, tmp_path: pathlib.Path) -> None:
    big = "x\n" * 1001
    huge = "a" * (520 * 1024)
    template = _repo(
        tmp_path,
        "hygiene-cases",
        {
            "docs/old.md": f"Legacy path: {HOST_PATH}\n",
            "conflict.txt": "<" * 7 + " HEAD\nours\n" + "=" * 7 + "\ntheirs\n" + ">" * 7 + " branch\n",
            "AGENTS.md": "line\n" * 81,
            "huge.txt": huge,
            "big.go": big,
            "data/module_budgets.json": json.dumps(
                {"notes.md": 2, "gone.md": 10, "docs/old.md": 5}, indent=2
            ),
            "notes.md": "one\ntwo\nthree\n",
        },
    )
    rc, out, err = _same_check(
        call, tmp_path, template, ["check", "--mode", "ci", "--only", "hygiene"], "hygiene-cases"
    )
    assert rc == 1
    for tag in ("[ABS_PATH]", "[CONFLICT]", "[BUDGET]", "[LARGE]", "[BLOAT]", "[MODULE_BUDGET]"):
        assert tag in err, (tag, err)
    assert "[MODULE_BUDGET] gone.md: declared in data/module_budgets.json but not tracked" in err
    assert "[MODULE_BUDGET] notes.md: 3 lines exceeds the declared 2-line" in err
    assert "[PASS] hygiene" not in out

    clean = _repo(tmp_path, "hygiene-clean", {"notes.txt": "clean\n"})
    rc, out, err = _same_check(
        call, tmp_path, clean, ["check", "--mode", "ci", "--only", "hygiene"], "hygiene-clean"
    )
    assert rc == 0, (out, err)
    assert "[PASS] hygiene: 2 tracked file(s) (size/lines/paths/conflicts/AST)." in out


def test_hygiene_malformed_configs_and_eol_pin(call, tmp_path: pathlib.Path) -> None:
    bad_json = _repo(tmp_path, "hygiene-bad-json", {"only.txt": "ok\n"})
    _write(bad_json / "data" / "repo_hygiene.json", "{bad")
    rc, out, err = call("go", ["-C", str(bad_json), "check", "--mode", "ci", "--only", "hygiene"])
    assert rc == 1 and "[PASS] hygiene" not in out
    assert "[BLOCK] data/repo_hygiene.json is not valid JSON:" in err
    assert "[NEXT] fix the input above and re-run `dfs-cli check`." in err

    bad_budget = _repo(tmp_path, "hygiene-bad-budget", {"only.txt": "ok\n"})
    _write(bad_budget / "data" / "module_budgets.json", json.dumps({"only.txt": 0}))
    rc, out, err = call("go", ["-C", str(bad_budget), "check", "--mode", "ci", "--only", "hygiene"])
    assert rc == 1 and "[PASS] hygiene" not in out
    assert "only.txt must map to a positive integer" in err

    pinned = _repo(tmp_path, "hygiene-eol", {".githooks/pre-commit": "#!/usr/bin/env sh\nexit 0\n"})
    rc, _, err = _same_check(
        call, tmp_path, pinned, ["check", "--mode", "ci", "--only", "hygiene"], "eol-missing"
    )
    assert rc == 1
    assert "[EOL_PIN] no attributes source found: .githooks/** text eol=lf" in err

    _write(pinned / ".gitattributes", ".githooks/** text eol=lf\n")
    _commit(pinned, "chore: pin eol")
    rc, out, err = _same_check(
        call, tmp_path, pinned, ["check", "--mode", "ci", "--only", "hygiene"], "eol-pinned"
    )
    assert rc == 0, (out, err)
    assert "[EOL_PIN]" not in err


def test_hygiene_baseline_round_trip_and_ratchet_guard(call, tmp_path: pathlib.Path) -> None:
    template = _repo(tmp_path, "hygiene-baseline", {"docs/old.md": f"Legacy: {HOST_PATH}\n"})
    oracle_repo, go_repo = _pair(template, tmp_path, "baseline")

    left = call("py", ["-C", str(oracle_repo), "check", "--emit-baseline"])
    right = call("go", ["-C", str(go_repo), "check", "--emit-baseline"])
    assert left == right, (left, right)
    assert right[0] == 0
    left_cfg = json.loads((oracle_repo / "data" / "repo_hygiene.json").read_text(encoding="utf-8"))
    right_cfg = json.loads((go_repo / "data" / "repo_hygiene.json").read_text(encoding="utf-8"))
    assert left_cfg == right_cfg
    assert right_cfg["ratchet"] == {"ABS_PATH|docs": 1}
    assert "Self-measured by --emit-baseline" in right_cfg["_provenance"]["note"]

    left = call("py", ["-C", str(oracle_repo), "check", "--mode", "ci", "--only", "hygiene"])
    right = call("go", ["-C", str(go_repo), "check", "--mode", "ci", "--only", "hygiene"])
    assert left == right, (left, right)
    assert right[0] == 0
    assert "(baseline tolerated: ABS_PATH|docs 1/1)" in right[1]

    left = call("py", ["-C", str(oracle_repo), "check", "--mode", "ci", "--only", "hygiene", "--ratchet-guard"])
    right = call("go", ["-C", str(go_repo), "check", "--mode", "ci", "--only", "hygiene", "--ratchet-guard"])
    assert left == right, (left, right)
    assert right[0] == 1
    assert "ratchet-guard: data/repo_hygiene.json not present at HEAD" in right[2]

    for repo in (oracle_repo, go_repo):
        _commit(repo, "chore: commit hygiene baseline")
    left = call("py", ["-C", str(oracle_repo), "check", "--mode", "ci", "--only", "hygiene", "--ratchet-guard"])
    right = call("go", ["-C", str(go_repo), "check", "--mode", "ci", "--only", "hygiene", "--ratchet-guard"])
    assert left == right, (left, right)
    assert right[0] == 0
    assert "[PASS] hygiene ratchet intact (1 buckets, no tolerance increase vs HEAD)" in right[1]

    for repo in (oracle_repo, go_repo):
        cfg_path = repo / "data" / "repo_hygiene.json"
        payload = json.loads(cfg_path.read_text(encoding="utf-8"))
        payload["ratchet"]["ABS_PATH|docs"] = 99
        _write(cfg_path, json.dumps(payload, indent=2) + "\n")
    left = call("py", ["-C", str(oracle_repo), "check", "--mode", "ci", "--only", "hygiene", "--ratchet-guard"])
    right = call("go", ["-C", str(go_repo), "check", "--mode", "ci", "--only", "hygiene", "--ratchet-guard"])
    assert left == right, (left, right)
    assert right[0] == 1
    assert "[BLOCK] hygiene ratchet violated" in right[2]
    assert "ABS_PATH|docs: 1 -> 99" in right[2]


def test_leak_tree_compares_with_oracle_and_redacts_secret(call, tmp_path: pathlib.Path) -> None:
    template = _repo(
        tmp_path,
        "leak-tree",
        {
            "settings.txt": f"TOKEN = '{SECRET}'\n",
            ".env": "FOO=bar\n",
            "notes.md": f"call {PKM}\npath={HOST_PATH}\n",
            "tests/fixtures/sample.txt": f"key = {SECRET}\n",
            "doc.md": f"example = {SECRET}  # dfs-leak-ignore\n",
        },
    )
    _write_bytes(template / "cache.dat", b"\xfe\xed\xfe\xed00000000")
    _write(template / "custom_allow" / "data.txt", f"k={SECRET}\n")
    _write(template / "extra.txt", f"x = '{SECRET}'  # ALLOW_TOKEN_LINE\n")
    _commit(template, "chore: seed leak corpus")
    _write(template / ".dfs" / "leak-allowlist", "path:custom_allow/*\nALLOW_TOKEN_LINE\n")

    rc, out, err = _same_check(
        call, tmp_path, template, ["check", "--mode", "ci", "--only", "leak"], "leak-tree"
    )
    assert rc == 1
    assert "[LINE] settings.txt:1: OpenAI/Anthropic key" in err
    assert "[NAME] .env: sensitive credential or key file" in err
    assert "[MAGIC] cache.dat: Java KeyStore (magic 0xFEEDFEED)" in err
    assert f"[PKM] notes.md:1: private vault/tooling reference '{PKM}'" in err
    assert "[ABS_PATH] notes.md:2: hardcoded machine-local absolute path" in err
    for exempt in ("sample.txt", "doc.md", "custom_allow/data.txt", "extra.txt"):
        assert exempt not in err
    assert ".env:1" not in err
    assert "[NAME]" in err
    assert SECRET not in (out + err)


def test_go_check_unreadable_tracked_files_block_leak_and_structure(call, tmp_path: pathlib.Path) -> None:
    """Intentional difference from v4.5.0 (#57): unreadable files cannot report clean.

    Reproducer: lock the only tracked `app.py` (exclusive handle on Windows, chmod 000 on
    POSIX) and run `check --mode ci --only leak|structure` or the full CI gate. v4.5.0
    exits 0 while claiming the file was verified or no Python modules exist. The Go
    candidate must block with the file named, keep a genuine no-Python repository as
    skip, and pass again once the file is readable.
    """
    no_python = _repo(tmp_path, "unreadable-none", {"notes.txt": "clean\n"})
    rc, out, err = call("go", ["-C", str(no_python), "check", "--mode", "ci", "--only", "structure"])
    assert rc == 0, (out, err)
    assert "[SKIP] structure: no Python modules found; native project tools must take over." in out
    rc, out, err = call("go", ["-C", str(no_python), "check", "--mode", "ci", "--only", "leak"])
    assert rc == 0, (out, err)
    assert "[PASS] leak(tree): verified 2 tracked file(s)." in out

    repo = _repo(tmp_path, "unreadable-all", {"app.py": "value = 1\n"})
    with _unreadable(repo / "app.py"):
        rc, out, err = call("go", ["-C", str(repo), "check", "--mode", "ci", "--only", "leak"])
        assert rc == 1, (out, err)
        assert "[PASS] leak(tree)" not in out and "[PASS] ci:" not in out
        assert "app.py" in err and "could not be read" in err
        assert "[FAIL] step: leak(tree)" in err and "[BLOCK] ci gate failed: leak" in err

        rc, out, err = call("go", ["-C", str(repo), "check", "--mode", "ci", "--only", "structure"])
        assert rc == 1, (out, err)
        assert "[SKIP] structure: no Python modules found" not in out
        assert "[PASS] structure:" not in out and "[PASS] ci:" not in out
        assert "app.py" in err and "could not be read" in err
        assert "[FAIL] step: structure" in err and "[BLOCK] ci gate failed: structure" in err

        rc, out, err = call("go", ["-C", str(repo), "check", "--mode", "ci"])
        assert rc == 1, (out, err)
        assert "[PASS] ci:" not in out
        assert "[SKIP] structure: no Python modules found" not in out
        assert "[BLOCK] ci gate failed:" in err and "structure" in err and "leak" in err
        assert "app.py" in err and "could not be read" in err

    rc, out, err = call("go", ["-C", str(repo), "check", "--mode", "ci", "--only", "leak"])
    assert rc == 0 and err == "", (out, err)
    assert "[PASS] leak(tree): verified 2 tracked file(s)." in out
    rc, out, err = call("go", ["-C", str(repo), "check", "--mode", "ci", "--only", "structure"])
    assert rc == 0 and err == "", (out, err)
    assert "[PASS] structure: 1 module(s)" in out
    rc, out, err = call("go", ["-C", str(repo), "check", "--mode", "ci"])
    assert rc == 0 and err == "", (out, err)
    assert "[PASS] ci: hygiene, structure, map-status, leak clean." in out


def test_go_check_partial_unreadable_blocks_until_restored(call, tmp_path: pathlib.Path) -> None:
    """Intentional difference from v4.5.0 (#57): partial unreadable coverage blocks.

    v4.5.0 reports the readable module count and passes while `extra.py` is unreadable;
    the Go candidate blocks until every discovered module can be read again.
    """
    repo = _repo(
        tmp_path,
        "unreadable-partial",
        {"app.py": "value = 1\n", "extra.py": "value = 2\n", "notes.txt": "clean\n"},
    )
    with _unreadable(repo / "extra.py"):
        rc, out, err = call("go", ["-C", str(repo), "check", "--mode", "ci", "--only", "structure"])
        assert rc == 1, (out, err)
        assert "[PASS] structure:" not in out and "[PASS] ci:" not in out
        assert "extra.py" in err and "could not be read" in err
        assert "[FAIL] step: structure" in err and "[BLOCK] ci gate failed: structure" in err

        rc, out, err = call("go", ["-C", str(repo), "check", "--mode", "ci", "--only", "leak"])
        assert rc == 1, (out, err)
        assert "[PASS] leak(tree)" not in out and "[PASS] ci:" not in out
        assert "extra.py" in err and "could not be read" in err
        assert "[FAIL] step: leak(tree)" in err and "[BLOCK] ci gate failed: leak" in err

        rc, out, err = call("go", ["-C", str(repo), "check", "--mode", "ci"])
        assert rc == 1, (out, err)
        assert "[PASS] ci:" not in out
        assert "[PASS] structure:" not in out and "[PASS] leak(tree)" not in out
        assert "[BLOCK] ci gate failed:" in err and "structure" in err and "leak" in err
        assert "extra.py" in err

    rc, out, err = call("go", ["-C", str(repo), "check", "--mode", "ci", "--only", "structure"])
    assert rc == 0 and err == "", (out, err)
    assert "[PASS] structure: 2 module(s)" in out
    rc, out, err = call("go", ["-C", str(repo), "check", "--mode", "ci", "--only", "leak"])
    assert rc == 0 and err == "", (out, err)
    assert "[PASS] leak(tree): verified 4 tracked file(s)." in out


def test_leak_private_custom_rules_and_errors(call, tmp_path: pathlib.Path) -> None:
    template = _repo(
        tmp_path,
        "leak-custom",
        {
            ".dfs.toml": '[leak]\nextra_patterns = ["INTERNAL-[0-9]{4}"]\n',
            "notes.md": "id INTERNAL-1234\n",
        },
    )
    _write(template / ".dfs" / "handoff.md", "private\n")
    assert git(template, "add", "-f", ".dfs/handoff.md").returncode == 0
    _commit(template, "chore: tracked private file")

    rc, out, err = _same_check(
        call, tmp_path, template, ["check", "--mode", "ci", "--only", "leak"], "leak-custom"
    )
    assert rc == 1
    assert "[PRIVATE] .dfs/handoff.md: private runtime/vault path must not be tracked" in err
    assert "[CUSTOM] notes.md:1: repository rule 'INTERNAL-[0-9]{4}' matched 'INTERNAL-1234'" in err

    bad = _repo(
        tmp_path,
        "leak-bad-regex",
        {".dfs.toml": '[leak]\nextra_patterns = ["("]\n', "notes.md": "ok\n"},
    )
    rc, out, err = call("go", ["-C", str(bad), "check", "--mode", "ci", "--only", "leak"])
    assert rc == 1 and "[PASS] ci:" not in out
    assert "[BLOCK] invalid leak regex '(':" in err
    assert "[BLOCK] ci gate failed: leak" in err

    bad_allow = _repo(tmp_path, "leak-bad-allow", {"notes.md": "ok\n"})
    _write(bad_allow / ".dfs" / "leak-allowlist", "(\n")
    rc, out, err = call("go", ["-C", str(bad_allow), "check", "--mode", "ci", "--only", "leak"])
    assert rc == 1 and "[PASS] ci:" not in out
    assert "leak allowlist unreadable: invalid regex in" in err
    assert "[BLOCK] ci gate failed: leak" in err


@pytest.mark.parametrize(
    "scenario", ["no-map", "fresh", "stale", "no-frontmatter", "unknown-sha"]
)
def test_map_status_compares_with_oracle(scenario: str, call, tmp_path: pathlib.Path) -> None:
    if scenario == "no-map":
        template = _repo(tmp_path, "map-no")
    else:
        template = init_git_repo(tmp_path / "map" / scenario)
        if scenario == "stale":
            _write(template / ".dfs.toml", "[gate]\nmap_max_stale_commits = 1\n")
            _commit(template, "chore: stale config")
        sha = git(template, "rev-parse", "HEAD").stdout.strip()
        if scenario == "fresh":
            body = f"---\ngenerated_at_sha: {sha}\n---\n# Map\n"
        elif scenario == "stale":
            body = f"---\ngenerated_at_sha: {sha}\n---\n# Map\n"
        elif scenario == "no-frontmatter":
            body = "# Map without frontmatter\n"
        else:
            body = "---\ngenerated_at_sha: deadbeefdeadbeefdeadbeefdeadbeefdeadbeef\n---\n# Map\n"
        _write(template / ".dfs" / "repo-map.md", body)
        if scenario == "stale":
            for index in range(3):
                _write(template / f"f{index}.txt", f"{index}\n")
                _commit(template, f"feat: step {index}")

    rc, out, err = _same_check(
        call, tmp_path, template, ["check", "--mode", "ci", "--only", "map-status"], f"map-{scenario}"
    )
    if scenario == "no-map":
        assert rc == 0 and "[SKIP] step: map-status (no .dfs/repo-map.md in this repository)" in out
    elif scenario == "fresh":
        assert rc == 0 and "[PASS] map-status: .dfs/repo-map.md is 0 commit(s) behind HEAD" in out
    elif scenario == "stale":
        assert rc == 1 and "is 3 commit(s) behind HEAD (limit=1" in err
        assert "[FAIL] step: map-status" in err
    elif scenario == "no-frontmatter":
        assert rc == 1 and "lacks 'generated_at_sha' frontmatter." in err
    else:
        assert rc == 1 and "is not a commit in this repository." in err


def test_surface_validation_and_baseline_flags_compare_with_oracle(call, tmp_path: pathlib.Path) -> None:
    template = _repo(tmp_path, "surface", {"notes.md": "clean\n"})

    for extra in ([], ["--mode", "ci", "--only", "leak"], ["--mode", "ci", "--emit-baseline"]):
        rc, out, err = _same_check(
            call,
            tmp_path,
            template,
            ["check", *extra, "--structure-base", "HEAD"],
            f"sb-{'-'.join(extra) or 'none'}",
        )
        assert rc == 1 and "bad usage: --structure-base requires --mode ci" in err

    rc, out, err = _same_check(
        call, tmp_path, template, ["check", "--mode", "stop", "--only", "leak"], "stop-only"
    )
    assert rc == 1
    assert err == (
        "[BLOCK] --only applies to --mode pre-commit|ci, not stop\n"
        "[NEXT] fix the input above and re-run `dfs-cli check`.\n"
    )

    rc, out, err = _same_check(
        call, tmp_path, template, ["check", "--mode", "stop", "--ratchet-guard"], "stop-ratchet"
    )
    assert (rc, out, err) == (0, "", "")

    oracle_repo, go_repo = _pair(template, tmp_path, "structure-baseline")
    left = call("py", ["-C", str(oracle_repo), "check", "--emit-baseline", "--only", "structure"])
    right = call("go", ["-C", str(go_repo), "check", "--emit-baseline", "--only", "structure"])
    assert left == right, (left, right)
    assert right[0] == 0
    left_cfg = json.loads((oracle_repo / "data" / "repo_structure.json").read_text(encoding="utf-8"))
    right_cfg = json.loads((go_repo / "data" / "repo_structure.json").read_text(encoding="utf-8"))
    assert left_cfg == right_cfg

    for base_args, name in (
        (["check", "--mode", "ci", "--only", "structure", "--structure-base", "HEAD"], "delta-empty"),
        (
            ["check", "--mode", "ci", "--only", "structure", "--structure-base", "history-not-fetched"],
            "delta-missing",
        ),
    ):
        rc, out, err = _same_check(call, tmp_path, template, base_args, name)
        if name == "delta-empty":
            assert rc == 0 and "0 Python module(s), no new findings" in out
        else:
            assert rc == 1 and "cannot resolve Git revision 'history-not-fetched'" in err


# --- pre-push (PR-V0) ---


def _push_pair(clis, tmp_path: pathlib.Path, template: pathlib.Path, args: list[str], name: str, stdin_text: str = ""):
    env = {**_strip_pythonpath(_isolated_git_env()), "GIT_CONFIG_GLOBAL": os.devnull, "PYTHONDONTWRITEBYTECODE": "1"}
    results = []
    for kind, repo in zip(("py", "go"), _pair(template, tmp_path, name)):
        proc = subprocess.run(
            [*clis[kind], "-C", str(repo), *args], cwd=str(tmp_path), env=env, input=stdin_text,
            capture_output=True, text=True, encoding="utf-8", errors="replace", timeout=15, check=False,
        )
        results.append((proc.returncode, proc.stdout, proc.stderr))
    assert results[0] == results[1], f"oracle={results[0]!r}\ngo={results[1]!r}"
    return results[1]


def test_pre_push_range_and_allowlist_compare_with_oracle(clis, tmp_path: pathlib.Path) -> None:
    tpl = _repo(tmp_path, "pp-range", {"base.txt": "b\n"})
    _write(tpl / ".dfs" / "leak-allowlist", "path:custom_allow/*\nALLOW_TOKEN_LINE\n")
    assert git(tpl, "add", "-f", ".dfs/leak-allowlist").returncode == 0
    _commit(tpl, "chore: allowlist")
    base = git(tpl, "rev-parse", "HEAD").stdout.strip()
    files = (("creds.py", f"K='{SECRET}'\n"), (".env", "X=1\n"), (".dfs/p.md", "x\n"),
             ("custom_allow/a.env", f"K='{SECRET}'\n"), ("note.py", f"K='{SECRET}' # ALLOW_TOKEN_LINE\n"), ("cust.py", "v = RULEN-1234\n"))
    for rel, body in files:
        _write(tpl / rel, body)
    _write(tpl / ".dfs.toml", '[leak]\nextra_patterns = ["RULEN-[0-9]+"]\n')
    assert git(tpl, "add", "-f", *(rel for rel, _ in files)).returncode == 0
    _commit(tpl, f"feat: add rules\n\n{PKM}\n{SECRET}")
    base_args = ["check", "--mode", "pre-push"]
    rc, out, err = _push_pair(clis, tmp_path, tpl, [*base_args, "--range", f"{base}..HEAD", "--budget-s", "0"], "range-leaks")
    assert rc == 1 and out == "" and "[leak] scanned 1/1 commit(s)" in err and "custom_allow" not in err and "note.py" not in err
    assert all(tag in err for tag in ("[LINE]", "[NAME]", "[PRIVATE]", "[PKM] commit:", "[CUSTOM]"))
    assert err.endswith("[BLOCK] pre-push leak scan failed (see findings above)\n[NEXT] clean the commits before pushing.\n")
    rc, out, err = _push_pair(clis, tmp_path, tpl, [*base_args, "--range", "bad..HEAD"], "bad-range")
    want_bad = "[BLOCK] leak(push): invalid revision range: bad..HEAD\n[NEXT] pass a range Git can resolve, e.g. `origin/main..HEAD`.\n"
    assert (rc, out, err) == (1, "", want_bad + "[BLOCK] pre-push leak scan failed (see findings above)\n[NEXT] clean the commits before pushing.\n")


def test_pre_push_move_stdin_and_open_pipe_compare_with_oracle(clis, tmp_path: pathlib.Path) -> None:
    tpl = _repo(tmp_path, "pp-move", {"s.txt": "s\n"})
    host = "root = 'D:/" + "Users/alice/project'"
    _write(tpl / "old.py", host + "\n")
    _commit(tpl, "feat: add path")
    sha1 = git(tpl, "rev-parse", "HEAD").stdout.strip()
    git(tpl, "rm", "-q", "old.py")
    _write(tpl / "moved.py", host + "\n")
    _commit(tpl, "refactor: move path")
    leak_tpl = _repo(tmp_path, "pp-stdin", {"b.txt": "b\n"})
    base = git(leak_tpl, "rev-parse", "HEAD").stdout.strip()
    assert git(leak_tpl, "update-ref", "refs/remotes/origin/main", base).returncode == 0
    _write(leak_tpl / "l.py", f"TOKEN = '{SECRET}'\n")
    _commit(leak_tpl, "feat: leak")
    leak_sha = git(leak_tpl, "rev-parse", "HEAD").stdout.strip()
    zero = "0" * 40
    cases = [(tpl, ["--range", f"{sha1}~1..{sha1}"], "", 1, "[ABS_PATH]"), (tpl, ["--range", f"{sha1}..HEAD"], "", 0, "[PASS]"),
             (leak_tpl, [], f"refs/heads/main {leak_sha} refs/heads/main {base}\n", 1, "[LINE]"),
             (leak_tpl, [], f"refs/heads/main {zero} refs/heads/main {base}\n", 0, "[PASS]"),
             (leak_tpl, [], f"refs/heads/topic {leak_sha} refs/heads/topic {zero}\n", 1, "[LINE]")]
    for idx, (target, extra, stdin_text, want_rc, needle) in enumerate(cases):
        rc, out, err = _push_pair(clis, tmp_path, target, ["check", "--mode", "pre-push", *extra], f"case-{idx}", stdin_text)
        assert (rc, out) == (want_rc, "") and needle in err, (rc, out, err)

    results = []
    for kind in ("py", "go"):
        proc = subprocess.Popen(
            [*clis[kind], "-C", str(tpl), "check", "--mode", "pre-push"], env=_strip_pythonpath(_isolated_git_env()),
            stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True, encoding="utf-8", errors="replace")
        try:
            rc = proc.wait(timeout=5)
            results.append((rc, proc.stdout.read(), proc.stderr.read()))
        finally:
            for stream in (proc.stdin, proc.stdout, proc.stderr):
                if stream:
                    stream.close()
    assert results[0] == results[1] == (0, "", "[PASS] leak-check (--push): 0 commits to scan.\n")
