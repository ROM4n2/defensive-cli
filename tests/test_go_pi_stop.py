"""Native Pi Stop failure-injection e2e tests (#47).

These tests drive the real Pi host with a local mock model and are skipped when Pi is
not installed. CLI-boundary JSON write failure coverage stays in test_go_interop.py.
Assertions inspect Pi's JSON event stream, extension verdicts, receipt state and
recovery paths instead of relying on process exit codes alone.
"""
from __future__ import annotations

import json
import os
import pathlib
import shutil
import subprocess
import threading
from collections.abc import Iterator
from contextlib import contextmanager
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

import pytest

from conftest import _isolated_git_env
from test_go_interop import (
    _pytest_bin_dir,
    _strip_pythonpath,
    _write,
    go_binary,
    make_project,
    read_state,
    state_file,
    worktree_tree_hash,
)


def _go(repo: pathlib.Path, go_binary: pathlib.Path, *args: str) -> tuple[int, str, str]:
    env = _strip_pythonpath(_isolated_git_env())
    env["PATH"] = str(_pytest_bin_dir()) + os.pathsep + env.get("PATH", "")
    env["PYTHONDONTWRITEBYTECODE"] = "1"
    proc = subprocess.run(
        [str(go_binary), "-C", str(repo), *args],
        cwd=str(repo),
        env=env,
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
        check=False,
    )
    return proc.returncode, proc.stdout, proc.stderr


def _pi_env(bin_dir: pathlib.Path | None, *, fault: str = "") -> dict[str, str]:
    env = _strip_pythonpath(_isolated_git_env())
    env["PYTHONDONTWRITEBYTECODE"] = "1"
    path = env.get("PATH", "")
    if bin_dir is None:
        names = ("dfs-cli.exe", "dfs-cli.cmd", "dfs-cli.bat", "dfs-cli") if os.name == "nt" else ("dfs-cli",)
        path = os.pathsep.join(
            entry
            for entry in path.split(os.pathsep)
            if entry and not any((pathlib.Path(entry) / name).is_file() for name in names)
        )
    else:
        path = str(bin_dir) + os.pathsep + path
    env["PATH"] = path
    if fault:
        env["DFS_FAULT_MODE"] = fault
    else:
        env.pop("DFS_FAULT_MODE", None)
    return env


@contextmanager
def _local_provider(calls: list[str]) -> Iterator[str]:
    class Handler(BaseHTTPRequestHandler):
        def do_POST(self) -> None:
            calls.append(self.rfile.read(int(self.headers["Content-Length"])).decode("utf-8"))
            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream")
            self.end_headers()

            def chunk(delta: dict, finish: str | None = None) -> str:
                payload = {
                    "id": "fixture",
                    "object": "chat.completion.chunk",
                    "created": 1,
                    "model": "dfs-fixture",
                    "choices": [{"index": 0, "delta": delta, "finish_reason": finish}],
                }
                return "data: " + json.dumps(payload) + "\n\n"

            body = (
                chunk({"role": "assistant", "content": "Fixture response."})
                + chunk({}, "stop")
                + "data: [DONE]\n\n"
            )
            self.wfile.write(body.encode("utf-8"))

        def log_message(self, format: str, *args: object) -> None:
            return None

    with ThreadingHTTPServer(("127.0.0.1", 0), Handler) as server:
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            yield f"http://127.0.0.1:{server.server_port}/v1"
        finally:
            server.shutdown()
            thread.join()


def _run_pi(
    pi: str, repo: pathlib.Path, profile: pathlib.Path, env: dict[str, str], *, timeout: int = 45
) -> tuple[subprocess.CompletedProcess[str], list[str], list[dict], list[dict]]:
    calls: list[str] = []
    profile.mkdir(parents=True, exist_ok=True)
    with _local_provider(calls) as url:
        models = {
            "providers": {
                "fixture": {
                    "baseUrl": url,
                    "api": "openai-completions",
                    "apiKey": "local-fixture",
                    "models": [{"id": "dfs-fixture"}],
                }
            }
        }
        (profile / "models.json").write_text(json.dumps(models), encoding="utf-8")
        proc = subprocess.run(
            [
                pi, "--agent-dir", str(profile), "--approve", "--no-session", "--no-tools",
                "--provider", "fixture", "--model", "dfs-fixture", "--mode", "json", "-p", "Reply briefly.",
            ],
            cwd=str(repo),
            env=env,
            capture_output=True,
            text=True,
            encoding="utf-8",
            errors="replace",
            timeout=timeout,
            check=False,
        )
    events: list[dict] = []
    for line in proc.stdout.splitlines():
        line = line.strip()
        if line.startswith("{"):
            try:
                events.append(json.loads(line))
            except json.JSONDecodeError:
                pass
    verdicts = [
        json.loads(line[len("[DFS-PI] "):])
        for line in proc.stderr.splitlines()
        if line.startswith("[DFS-PI] ")
    ]
    return proc, calls, events, verdicts


def _dfs_stop_entries(events: list[dict]) -> list[dict]:
    return [
        event["entry"]
        for event in events
        if event.get("type") == "entry_appended"
        and event.get("entry", {}).get("customType") == "dfs-stop"
    ]


def _assert_pi_settled(events: list[dict]) -> None:
    settled = [event for event in events if event.get("type") == "agent_settled"]
    assert settled == [{"type": "agent_settled", "aborted": False}], [
        event.get("type") for event in events
    ]


def _pi_repo(path: pathlib.Path, go_binary: pathlib.Path, *, config: str = "") -> pathlib.Path:
    repo = make_project(path, extra={".dfs.toml": config} if config else None)
    rc, out, err = _go(repo, go_binary, "install", "--agent", "pi")
    assert rc == 0, (out, err)
    return repo


def _assert_pi_pass(
    pi: str, repo: pathlib.Path, profile: pathlib.Path, env: dict[str, str]
) -> tuple[list[str], list[dict]]:
    proc, calls, events, verdicts = _run_pi(pi, repo, profile, env)
    assert proc.returncode == 0, proc.stdout + proc.stderr
    assert verdicts == [
        {"status": "pass", "basis": "receipt", "tree_hash": worktree_tree_hash(repo)}
    ]
    assert len(calls) == 1
    assert _dfs_stop_entries(events) == []
    _assert_pi_settled(events)
    return calls, events


@pytest.fixture(scope="session")
def pi_binary() -> str:
    pi = shutil.which("pi")
    if pi is None:
        pytest.skip("Pi is not installed; native Stop fault injection is unverified")
    return pi


@pytest.fixture(scope="session")
def fault_shim(pi_binary: str, tmp_path_factory: pytest.TempPathFactory) -> pathlib.Path:
    out_dir = tmp_path_factory.mktemp("fault-shim")
    exe = out_dir / ("dfs-cli.exe" if os.name == "nt" else "dfs-cli")
    source = out_dir / "shim.go"
    source.write_text(
        """package main

import (
	"fmt"
	"os"
	"time"
)

func main() {
	switch os.Getenv("DFS_FAULT_MODE") {
	case "exit":
		fmt.Fprintln(os.Stderr, "simulated guard crash")
		os.Exit(1)
	case "timeout":
		time.Sleep(30 * time.Second)
	case "empty":
		return
	case "badjson":
		fmt.Print("not json")
	}
}
""",
        encoding="utf-8",
    )
    env = os.environ.copy()
    env["CGO_ENABLED"] = "0"
    env.pop("GOOS", None)
    env.pop("GOARCH", None)
    proc = subprocess.run(
        ["go", "build", "-o", str(exe), str(source)],
        env=env,
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
        check=False,
    )
    assert proc.returncode == 0, f"shim build failed:\n{proc.stdout}\n{proc.stderr}"
    return exe


def test_go_pi_stop_clean_tree_is_clean_not_pass(
    pi_binary: str, go_binary: pathlib.Path, tmp_path: pathlib.Path
) -> None:
    repo = _pi_repo(tmp_path / "valid", go_binary)
    assert _go(repo, go_binary, "run")[0] == 0
    before = read_state(repo)
    proc, calls, events, verdicts = _run_pi(
        pi_binary, repo, tmp_path / "profile", _pi_env(go_binary.parent)
    )
    assert proc.returncode == 0 and len(calls) == 1
    assert verdicts == [{"status": "clean"}]
    assert _dfs_stop_entries(events) == []
    _assert_pi_settled(events)
    assert read_state(repo) == before


def test_go_pi_stop_stale_receipt_blocks_and_recovers(
    pi_binary: str, go_binary: pathlib.Path, tmp_path: pathlib.Path
) -> None:
    real = _pi_env(go_binary.parent)
    repo = _pi_repo(tmp_path / "stale", go_binary)
    assert _go(repo, go_binary, "run")[0] == 0
    before = read_state(repo)
    _write(repo / "dirty.py", "X = 1\n")
    proc, calls, events, verdicts = _run_pi(pi_binary, repo, tmp_path / "profile", real)
    assert proc.returncode == 0, proc.stdout + proc.stderr
    assert [verdict["status"] for verdict in verdicts] == ["blocked"]
    assert "3 consecutive blocks" in verdicts[0]["reason"]
    assert len(calls) == 3
    entries = _dfs_stop_entries(events)
    assert len(entries) == 2
    assert "attempt 1/3" in entries[0]["content"] and "attempt 2/3" in entries[1]["content"]
    _assert_pi_settled(events)
    after = read_state(repo)
    assert after["tree_hash"] == before["tree_hash"] and after["fail_count"] == 3
    assert _go(repo, go_binary, "run")[0] == 0
    recovered = read_state(repo)
    assert recovered["tree_hash"] == worktree_tree_hash(repo) and recovered["fail_count"] == 0
    _assert_pi_pass(pi_binary, repo, tmp_path / "profile-recover", real)
    assert read_state(repo) == recovered


def test_go_pi_stop_targeted_receipt_blocks_and_recovers(
    pi_binary: str, go_binary: pathlib.Path, tmp_path: pathlib.Path
) -> None:
    real = _pi_env(go_binary.parent)
    repo = _pi_repo(tmp_path / "targeted", go_binary, config="[gate]\nmax_stop_failures = 1\n")
    _write(repo / "dirty.py", "X = 1\n")
    rc, out, err = _go(repo, go_binary, "run", "tests/test_sample.py")
    assert rc == 0 and "targeted pass (no stop-gate receipt): tests/test_sample.py" in out, (out, err)
    assert not state_file(repo).exists()
    proc, calls, events, verdicts = _run_pi(pi_binary, repo, tmp_path / "profile", real)
    assert proc.returncode == 0 and len(calls) == 1
    assert [verdict["status"] for verdict in verdicts] == ["blocked"]
    assert "1 consecutive blocks" in verdicts[0]["reason"] and "verified=none" in verdicts[0]["reason"]
    assert _dfs_stop_entries(events) == []
    _assert_pi_settled(events)
    after = read_state(repo)
    assert after["tree_hash"] == "" and after["fail_count"] == 1
    assert _go(repo, go_binary, "run")[0] == 0
    _assert_pi_pass(pi_binary, repo, tmp_path / "profile-recover", real)


def test_go_pi_stop_retry_exhaustion_blocks(
    pi_binary: str, go_binary: pathlib.Path, tmp_path: pathlib.Path
) -> None:
    real = _pi_env(go_binary.parent)
    repo = _pi_repo(tmp_path / "cap", go_binary, config="[gate]\nmax_stop_failures = 10\n")
    assert _go(repo, go_binary, "run")[0] == 0
    before = read_state(repo)
    _write(repo / "dirty.py", "X = 1\n")
    proc, calls, events, verdicts = _run_pi(pi_binary, repo, tmp_path / "profile", real)
    assert proc.returncode == 0 and len(calls) == 4
    assert [verdict["status"] for verdict in verdicts] == ["blocked"]
    assert "attempt 4/10" in verdicts[0]["reason"]
    assert len(_dfs_stop_entries(events)) == 3
    _assert_pi_settled(events)
    after = read_state(repo)
    assert after["tree_hash"] == before["tree_hash"] and after["fail_count"] == 4


@pytest.mark.parametrize(
    "scenario, fault",
    [("exit", "exit"), ("timeout", "timeout"), ("missing", ""), ("badjson", "badjson")],
)
def test_go_pi_stop_guard_faults_are_unavailable(
    pi_binary: str,
    go_binary: pathlib.Path,
    fault_shim: pathlib.Path,
    tmp_path: pathlib.Path,
    scenario: str,
    fault: str,
) -> None:
    repo = _pi_repo(tmp_path / "repo", go_binary)
    assert _go(repo, go_binary, "run")[0] == 0
    before = read_state(repo)
    env = _pi_env(None) if scenario == "missing" else _pi_env(fault_shim.parent, fault=fault)
    proc, calls, events, verdicts = _run_pi(pi_binary, repo, tmp_path / "profile", env, timeout=60)
    assert proc.returncode == 0, proc.stdout + proc.stderr
    assert len(calls) == 1
    assert len(verdicts) == 1 and verdicts[0]["status"] == "unavailable", verdicts
    assert verdicts[0].get("reason")
    assert _dfs_stop_entries(events) == []
    _assert_pi_settled(events)
    assert read_state(repo) == before

    proc, calls, events, verdicts = _run_pi(
        pi_binary, repo, tmp_path / "profile-recover", _pi_env(go_binary.parent)
    )
    assert proc.returncode == 0 and len(calls) == 1
    assert verdicts == [{"status": "clean"}]
    assert read_state(repo) == before


def test_go_pi_stop_empty_output_is_unavailable(
    pi_binary: str,
    go_binary: pathlib.Path,
    fault_shim: pathlib.Path,
    tmp_path: pathlib.Path,
) -> None:
    """#72 dfs-stop/1 contract: empty stdout + exit 0 is unavailable, never pass."""
    repo = _pi_repo(tmp_path / "repo", go_binary)
    assert _go(repo, go_binary, "run")[0] == 0
    before = read_state(repo)
    _write(repo / "dirty.py", "X = 1\n")
    proc, calls, events, verdicts = _run_pi(
        pi_binary, repo, tmp_path / "profile", _pi_env(fault_shim.parent, fault="empty")
    )
    assert proc.returncode == 0, proc.stdout + proc.stderr
    assert len(calls) == 1
    assert len(verdicts) == 1 and set(verdicts[0]) == {"status", "reason"}
    assert verdicts[0]["status"] == "unavailable" and verdicts[0]["reason"]
    assert _dfs_stop_entries(events) == []
    _assert_pi_settled(events)
    after = read_state(repo)
    assert after["tree_hash"] == before["tree_hash"] and after["fail_count"] == 0
