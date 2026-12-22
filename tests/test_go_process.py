"""PR2 contract tests: Go process layer timeouts, stream draining, stdin, cwd/argv and cleanup.

The probe is a test-only Go command under go/tests/processprobe (classified as test code by
ADR-0002). Real child processes exercise timeout, cancellation, descendant pipe holding and
process-tree reclamation on the host platform. Process scenarios are serial: Go and Python
never write the same worktree state at the same time.
"""
from __future__ import annotations

import ctypes
import json
import os
import pathlib
import shutil
import subprocess
import sys
import textwrap
import time

import pytest

from conftest import _isolated_git_env, init_git_repo

ROOT = pathlib.Path(__file__).resolve().parents[1]
GO_DIR = ROOT / "go"


def _build_go(tmp_path_factory: pytest.TempPathFactory, package: str, name: str, key: str) -> pathlib.Path:
    out_dir = tmp_path_factory.mktemp(key)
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
    assert binary.is_file()
    return binary


@pytest.fixture(scope="session")
def probe_binary(tmp_path_factory: pytest.TempPathFactory) -> pathlib.Path:
    return _build_go(tmp_path_factory, "./tests/processprobe", "processprobe", "process-probe")


@pytest.fixture(scope="session")
def go_cli(tmp_path_factory: pytest.TempPathFactory) -> pathlib.Path:
    return _build_go(tmp_path_factory, "./cmd/dfs-cli", "dfs-cli", "process-cli")


def _probe_env() -> dict[str, str]:
    env = os.environ.copy()
    env["PYTHONDONTWRITEBYTECODE"] = "1"
    env["PYTHONIOENCODING"] = "utf-8"
    return env


def _python_argv(code: str, *args: str) -> list[str]:
    return [sys.executable, "-c", textwrap.dedent(code), *args]


def _run_probe(
    probe: pathlib.Path,
    cwd: pathlib.Path,
    argv: list[str],
    *,
    timeout_s: float | None = None,
    cancel_after_s: float | None = None,
    cancel_when_file: pathlib.Path | None = None,
    env: dict[str, str] | None = None,
) -> tuple[dict[str, object], float]:
    command = [str(probe), "-dir", str(cwd)]
    if timeout_s is not None:
        command += ["-timeout", f"{int(round(timeout_s * 1000))}ms"]
    if cancel_after_s is not None:
        command += ["-cancel-after", f"{int(round(cancel_after_s * 1000))}ms"]
    if cancel_when_file is not None:
        command += ["-cancel-when-file", str(cancel_when_file)]
    command += ["--", *argv]
    started = time.monotonic()
    proc = subprocess.run(
        command,
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
        env=env or _probe_env(),
        timeout=15,
        check=False,
    )
    elapsed = time.monotonic() - started
    assert proc.returncode == 0, (
        f"probe failed: rc={proc.returncode}\nstdout={proc.stdout[:2000]}\nstderr={proc.stderr[:2000]}"
    )
    return json.loads(proc.stdout), elapsed


if os.name == "nt":
    _kernel32 = ctypes.WinDLL("kernel32", use_last_error=True)
    _kernel32.OpenProcess.argtypes = [ctypes.c_uint32, ctypes.c_int, ctypes.c_uint32]
    _kernel32.OpenProcess.restype = ctypes.c_void_p
    _kernel32.GetExitCodeProcess.argtypes = [ctypes.c_void_p, ctypes.POINTER(ctypes.c_uint32)]
    _kernel32.GetExitCodeProcess.restype = ctypes.c_int
    _kernel32.CloseHandle.argtypes = [ctypes.c_void_p]
    _kernel32.CloseHandle.restype = ctypes.c_int


def _pid_alive(pid: int) -> bool:
    if pid <= 0:
        return False
    if os.name == "nt":
        handle = _kernel32.OpenProcess(0x1000, 0, pid)
        if not handle:
            return False
        try:
            code = ctypes.c_uint32()
            if not _kernel32.GetExitCodeProcess(handle, ctypes.byref(code)):
                return False
            return code.value == 259
        finally:
            _kernel32.CloseHandle(handle)
    try:
        os.kill(pid, 0)
    except ProcessLookupError:
        return False
    except PermissionError:
        return True
    return True


def _wait_pid_gone(pid: int, timeout: float = 3.0) -> bool:
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        if not _pid_alive(pid):
            return True
        time.sleep(0.02)
    return not _pid_alive(pid)


def _read_pids(path: pathlib.Path, minimum: int = 2, timeout: float = 3.0) -> list[int]:
    deadline = time.monotonic() + timeout
    last = ""
    while time.monotonic() < deadline:
        if path.is_file():
            last = path.read_text(encoding="utf-8", errors="replace")
            pids = sorted({int(field) for field in last.split() if field.isdigit()})
            if len(pids) >= minimum:
                return pids
        time.sleep(0.02)
    raise AssertionError(f"expected at least {minimum} pids in {path}, last content: {last!r}")


TREE_SCRIPT = """
import os
import subprocess
import sys
import time

pidfile = sys.argv[1]
early_exit = len(sys.argv) > 2 and sys.argv[2] == "exit"
counter = os.environ.get("DFS_PROCESS_COUNTER")
if counter:
    with open(counter, "a", encoding="utf-8") as handle:
        handle.write("start\\n")
child = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(60)"])
with open(pidfile, "a", encoding="utf-8") as handle:
    handle.write(f"{os.getpid()}\\n{child.pid}\\n")
if early_exit:
    sys.exit(0)
time.sleep(60)
"""


def test_timeout_reaps_descendant_holding_pipes(tmp_path: pathlib.Path, probe_binary: pathlib.Path) -> None:
    pidfile = tmp_path / "pids.txt"
    payload, elapsed = _run_probe(
        probe_binary,
        tmp_path,
        _python_argv(TREE_SCRIPT, str(pidfile)),
        timeout_s=1.2,
    )
    assert payload["outcome"] == "timed_out", payload
    assert payload["cleanup_error"] == ""
    assert elapsed < 5.0, f"timeout return took {elapsed:.2f}s"
    pids = _read_pids(pidfile)
    assert len(pids) >= 2
    for pid in pids:
        assert _wait_pid_gone(pid), f"process {pid} survived timeout cleanup"


def test_timeout_when_descendant_outlives_exited_parent(
    tmp_path: pathlib.Path, probe_binary: pathlib.Path
) -> None:
    pidfile = tmp_path / "pids.txt"
    payload, elapsed = _run_probe(
        probe_binary,
        tmp_path,
        _python_argv(TREE_SCRIPT, str(pidfile), "exit"),
        timeout_s=1.2,
    )
    assert payload["outcome"] == "timed_out", payload
    assert payload["cleanup_error"] == ""
    assert elapsed < 5.0, f"timeout return took {elapsed:.2f}s"
    pids = _read_pids(pidfile)
    for pid in pids:
        assert _wait_pid_gone(pid), f"process {pid} survived timeout cleanup"


def test_cancel_reaps_tree_and_runs_command_once(tmp_path: pathlib.Path, probe_binary: pathlib.Path) -> None:
    pidfile = tmp_path / "pids.txt"
    counter = tmp_path / "counter.txt"
    env = _probe_env()
    env["DFS_PROCESS_COUNTER"] = str(counter)
    payload, elapsed = _run_probe(
        probe_binary,
        tmp_path,
        _python_argv(TREE_SCRIPT, str(pidfile)),
        cancel_when_file=pidfile,
        env=env,
    )
    assert payload["outcome"] == "canceled", payload
    assert payload["cleanup_error"] == ""
    assert elapsed < 5.0, f"cancel return took {elapsed:.2f}s"
    pids = _read_pids(pidfile)
    for pid in pids:
        assert _wait_pid_gone(pid), f"process {pid} survived cancel cleanup"
    assert counter.read_text(encoding="utf-8").splitlines() == ["start"]


def test_large_dual_stream_output_is_complete(tmp_path: pathlib.Path, probe_binary: pathlib.Path) -> None:
    size = 512 * 1024
    script = f"""
import os
import threading

SIZE = {size}

def write(fd, byte, tail):
    data = byte * SIZE
    view = memoryview(data)
    while view:
        written = os.write(fd, view)
        view = view[written:]
    os.write(fd, tail)

first = threading.Thread(target=write, args=(1, b"O", b"OUT-END"))
second = threading.Thread(target=write, args=(2, b"E", b"ERR-END"))
first.start()
second.start()
first.join()
second.join()
"""
    payload, _ = _run_probe(probe_binary, tmp_path, _python_argv(script), timeout_s=10.0)
    assert payload["outcome"] == "completed", payload["outcome"]
    assert payload["exit_code"] == 0
    assert payload["cleanup_error"] == ""
    assert payload["stdout"] == "O" * size + "OUT-END"
    assert payload["stderr"] == "E" * size + "ERR-END"


def test_child_stdin_is_non_interactive(tmp_path: pathlib.Path, probe_binary: pathlib.Path) -> None:
    out_file = tmp_path / "probe.out"
    err_file = tmp_path / "probe.err"
    code = "import sys; data = sys.stdin.buffer.read(); sys.stdout.write(f'READ={len(data)}')"
    command = [
        str(probe_binary),
        "-dir",
        str(tmp_path),
        "-timeout",
        "3s",
        "--",
        *_python_argv(code),
    ]
    with open(out_file, "wb") as out_handle, open(err_file, "wb") as err_handle:
        proc = subprocess.Popen(
            command,
            stdin=subprocess.PIPE,
            stdout=out_handle,
            stderr=err_handle,
            env=_probe_env(),
        )
        try:
            started = time.monotonic()
            returncode = proc.wait(timeout=8)
            elapsed = time.monotonic() - started
        finally:
            if proc.stdin is not None:
                proc.stdin.close()
    assert returncode == 0, err_file.read_text(encoding="utf-8", errors="replace")
    payload = json.loads(out_file.read_text(encoding="utf-8"))
    assert payload["outcome"] == "completed", payload
    assert payload["exit_code"] == 0
    assert payload["stdout"] == "READ=0"
    assert elapsed < 5.0, f"stdin EOF path took {elapsed:.2f}s"


def test_cwd_and_argv_with_spaces_and_unicode(tmp_path: pathlib.Path, probe_binary: pathlib.Path) -> None:
    repo_dir = tmp_path / "repo with spaces 中文"
    repo_dir.mkdir()
    tool_dir = tmp_path / "tool bin 目录"
    tool_dir.mkdir()
    copied_probe = tool_dir / probe_binary.name
    shutil.copy2(probe_binary, copied_probe)
    if os.name != "nt":
        copied_probe.chmod(0o755)
    args = ["arg with spaces", "中文参数", 'quote"and\\slash', "--dash-after-terminator"]
    script = (
        "import json, os, sys; "
        "print(json.dumps({'cwd': os.getcwd(), 'argv': sys.argv[1:]}, ensure_ascii=True))"
    )
    payload, _ = _run_probe(copied_probe, repo_dir, _python_argv(script, *args), timeout_s=5.0)
    assert payload["outcome"] == "completed", payload
    assert payload["exit_code"] == 0
    inner = json.loads(str(payload["stdout"]))
    expected_cwd = os.path.normcase(os.path.realpath(str(repo_dir)))
    actual_cwd = os.path.normcase(os.path.realpath(str(inner["cwd"])))
    assert actual_cwd == expected_cwd
    assert inner["argv"] == args


def test_process_outcomes_are_typed(tmp_path: pathlib.Path, probe_binary: pathlib.Path) -> None:
    missing = tmp_path / "missing dir 中文" / "no-such-engine"
    payload, _ = _run_probe(probe_binary, tmp_path, [str(missing)], timeout_s=5.0)
    assert payload["outcome"] == "start_failed", payload
    assert payload["not_found"] is True
    assert payload["error"]
    assert payload["cleanup_error"] == ""

    code = "import sys; sys.stdout.write('some out'); sys.stderr.write('some err'); sys.exit(7)"
    payload, _ = _run_probe(probe_binary, tmp_path, _python_argv(code), timeout_s=5.0)
    assert payload["outcome"] == "completed"
    assert payload["exit_code"] == 7
    assert payload["stdout"] == "some out"
    assert payload["stderr"] == "some err"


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


def _cli_repo(path: pathlib.Path, files: dict[str, str]) -> pathlib.Path:
    repo = init_git_repo(path)
    (repo / "pytest.ini").write_text("[pytest]\n", encoding="utf-8", newline="\n")
    for rel, content in files.items():
        target = repo / rel
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_text(content, encoding="utf-8", newline="\n")
    return repo


def _call_go_cli(
    go_cli: pathlib.Path, repo: pathlib.Path, args: list[str], env: dict[str, str]
) -> tuple[int, str, str]:
    proc = subprocess.run(
        [str(go_cli), "-C", str(repo), *args],
        cwd=str(repo),
        env=env,
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
        check=False,
    )
    return proc.returncode, proc.stdout, proc.stderr


def _cli_env(tmp_path: pathlib.Path, *, include_pytest: bool) -> dict[str, str]:
    env = _isolated_git_env()
    gitconfig = tmp_path / ".test-gitconfig"
    gitconfig.write_text("[core]\n\tquotePath = false\n", encoding="utf-8", newline="\n")
    env["GIT_CONFIG_GLOBAL"] = str(gitconfig)
    env["PYTHONDONTWRITEBYTECODE"] = "1"
    pytest_dir = _pytest_bin_dir().resolve()
    path_parts = []
    for part in env.get("PATH", "").split(os.pathsep):
        if not part:
            continue
        if not include_pytest and pathlib.Path(part).resolve() == pytest_dir:
            continue
        path_parts.append(part)
    if include_pytest:
        path_parts.insert(0, str(pytest_dir))
    env["PATH"] = os.pathsep.join(path_parts)
    return env


def test_cli_distinguishes_engine_failure_zero_cases_and_missing_engine(
    tmp_path: pathlib.Path, go_cli: pathlib.Path
) -> None:
    failure_repo = _cli_repo(
        tmp_path / "failure",
        {"tests/test_fail.py": "def test_fail():\n    assert False\n"},
    )
    rc, out, err = _call_go_cli(go_cli, failure_repo, ["run"], _cli_env(tmp_path, include_pytest=True))
    lines = err.strip().splitlines()
    assert rc == 1, (out, err)
    assert len(lines) == 2, err
    assert lines[0].startswith("[BLOCK] run: ") and "exited 1" in lines[0]
    assert lines[1].startswith("[NEXT] ")

    zero_repo = _cli_repo(
        tmp_path / "zero",
        {"tests/test_empty.py": "def helper():\n    return True\n"},
    )
    rc, out, err = _call_go_cli(go_cli, zero_repo, ["run"], _cli_env(tmp_path, include_pytest=True))
    lines = err.strip().splitlines()
    assert rc == 1, (out, err)
    assert len(lines) == 2, err
    assert lines[0] == "[BLOCK] run: zero test cases executed — pytest collected nothing."
    assert lines[1].startswith("[NEXT] ")

    missing_repo = _cli_repo(
        tmp_path / "missing",
        {"tests/test_ok.py": "def test_ok():\n    assert True\n"},
    )
    missing_env = _cli_env(tmp_path, include_pytest=False)
    git_executable = shutil.which("git")
    assert git_executable, "git must be available"
    git_dir = pathlib.Path(git_executable).resolve().parent
    existing = missing_env["PATH"].split(os.pathsep)
    if str(git_dir) not in existing:
        missing_env["PATH"] = os.pathsep.join([str(git_dir), *existing])
    assert shutil.which("pytest", path=missing_env["PATH"]) is None
    rc, out, err = _call_go_cli(go_cli, missing_repo, ["run"], missing_env)
    lines = err.strip().splitlines()
    assert rc == 1, (out, err)
    assert len(lines) == 2, err
    assert lines[0] == "[BLOCK] run: test engine 'pytest' is not on PATH"
    assert lines[1] == "[NEXT] install it, or fix the configured command in .dfs.toml."
