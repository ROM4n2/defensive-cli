"""Opt-in native Pi smoke test: put Pi 1.10 and the installed dfs-cli on PATH."""
from __future__ import annotations

import json
import pathlib
import shutil
import subprocess
import sys
import threading
from collections.abc import Callable, Iterator
from contextlib import contextmanager
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

import pytest

from conftest import git, init_git_repo, write_dfs_toml

_STATUS_PREFIX = "[DFS-PI] "


def _dfs(
    repo: pathlib.Path,
    *args: str,
    expected: int = 0,
    env: dict[str, str] | None = None,
    timeout: int = 60,
) -> subprocess.CompletedProcess[str]:
    entry_point = shutil.which("dfs-cli")
    assert entry_point is not None, "Install the package and put dfs-cli on PATH before running E2E tests."
    result = subprocess.run(
        [entry_point, *args],
        cwd=repo,
        env=env,
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
        timeout=timeout,
        check=False,
    )
    assert result.returncode == expected, (
        f"{result.args!r} exited {result.returncode}, expected {expected}\n"
        f"stdout:\n{result.stdout}\nstderr:\n{result.stderr}"
    )
    return result


def _completion(content: dict[str, str], finish: str | None = None) -> str:
    payload = {
        "id": "fixture",
        "object": "chat.completion.chunk",
        "created": 1,
        "model": "dfs-fixture",
        "choices": [{"index": 0, "delta": content, "finish_reason": finish}],
    }
    return "data: " + json.dumps(payload) + "\n\n"


@contextmanager
def _local_provider(on_request: Callable[[str], None]) -> Iterator[str]:
    class Handler(BaseHTTPRequestHandler):
        def do_POST(self) -> None:
            body = self.rfile.read(int(self.headers["Content-Length"])).decode()
            on_request(body)
            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream")
            self.end_headers()
            response = _completion({"role": "assistant", "content": "Fixture response."})
            response += _completion({}, "stop") + "data: [DONE]\n\n"
            self.wfile.write(response.encode())

        def log_message(self, format: str, *args: object) -> None:
            return None  # Keep the synthetic provider quiet.

    with ThreadingHTTPServer(("127.0.0.1", 0), Handler) as server:
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            yield f"http://127.0.0.1:{server.server_port}/v1"
        finally:
            server.shutdown()
            thread.join()


def _pi_run(pi: str, repo: pathlib.Path, agent: pathlib.Path, url: str) -> subprocess.CompletedProcess[str]:
    agent.mkdir()
    models = {"providers": {"fixture": {
        "baseUrl": url, "api": "openai-completions", "apiKey": "local-fixture",
        "models": [{"id": "dfs-fixture"}],
    }}}
    (agent / "models.json").write_text(json.dumps(models), encoding="utf-8")
    return subprocess.run(
        [pi, "--agent-dir", str(agent), "--approve", "--no-session", "--no-tools",
         "--provider", "fixture", "--model", "dfs-fixture", "--mode", "json", "-p", "Reply briefly."],
        cwd=repo, capture_output=True, encoding="utf-8", timeout=45, check=False,
    )


@pytest.mark.parametrize("scenario", ["verified", "stale", "recover", "cap", "no_retry"])
def test_pi_project_stop_hook(tmp_path: pathlib.Path, scenario: str) -> None:
    pi = shutil.which("pi")
    if pi is None:
        pytest.skip("Pi is not installed; install Pi 1.10 to run this optional native smoke test")
    repo = init_git_repo(tmp_path / "example repo")
    limit = {"cap": 10, "no_retry": 1}.get(scenario)
    extra = "" if limit is None else f"[gate]\nmax_stop_failures = {limit}"
    write_dfs_toml(repo, command=[sys.executable, "-m", "pytest", "-q", "-p", "no:cacheprovider"], extra=extra)
    (repo / ".gitignore").write_bytes(b"__pycache__/\n")
    (repo / "test_fixture.py").write_bytes(b"def test_always_passes():\n    assert True\n")
    assert git(repo, "add", ".dfs.toml", ".gitignore", "test_fixture.py").returncode == 0
    assert git(repo, "commit", "-m", "test fixture").returncode == 0
    _dfs(repo, "install", "--agent", "pi")
    (repo / "value.txt").write_bytes(b"1\n")
    _dfs(repo, "run")
    if scenario != "verified":
        (repo / "value.txt").write_bytes(b"2\n")

    calls: list[str] = []

    def respond(body: str) -> None:
        calls.append(body)
        if len(calls) == 2 and scenario == "recover":
            _dfs(repo, "run")

    with _local_provider(respond) as url:
        result = _pi_run(pi, repo, tmp_path / "pi-profile", url)

    assert result.returncode == 0, result.stdout + result.stderr
    assert all(json.loads(line) for line in result.stdout.splitlines())
    verdicts = [json.loads(line[len(_STATUS_PREFIX):]) for line in result.stderr.splitlines()
                if line.startswith(_STATUS_PREFIX)]
    expected = "blocked" if scenario in {"stale", "cap", "no_retry"} else "pass"
    assert [verdict["status"] for verdict in verdicts] == [expected], result.stderr
    expected_calls = {"verified": 1, "recover": 2, "stale": 3, "cap": 4, "no_retry": 1}[scenario]
    assert len(calls) == expected_calls
    if expected_calls > 1:
        assert "does not match the last verified tree" in calls[1]
    if scenario == "stale":
        assert "attempt 2/3" in calls[2]

    if scenario in {"stale", "cap", "no_retry"}:
        state = json.loads((repo / ".git" / "dfs-state.json").read_text(encoding="utf-8"))
        assert state["fail_count"] == expected_calls
    if scenario == "cap":
        assert "attempt 3/10" in calls[3]
        assert "attempt 4/10" in verdicts[0]["reason"]
    if scenario == "no_retry":
        assert "1 consecutive blocks" in verdicts[0]["reason"]


def test_pi_accepts_zero_config_flat_pytest_receipt(tmp_path: pathlib.Path) -> None:
    pi = shutil.which("pi")
    if pi is None:
        pytest.skip("Pi is not installed; install Pi 1.10 to run this optional native smoke test")
    repo = init_git_repo(tmp_path / "flat repo")
    (repo / "calc.py").write_bytes(b"def square(n): return n*n\n")
    (repo / "test_calc.py").write_bytes(b"from calc import square\ndef test_negative(): assert square(-3) == 9\n")
    _dfs(repo, "install", "--agent", "pi")
    calls: list[str] = []
    _dfs(repo, "run")
    with _local_provider(calls.append) as url:
        result = _pi_run(pi, repo, tmp_path / "pi-profile", url)
    assert result.returncode == 0, result.stdout + result.stderr
    lines = [line for line in result.stderr.splitlines() if line.startswith(_STATUS_PREFIX)]
    assert [json.loads(line[len(_STATUS_PREFIX):])["status"] for line in lines] == ["pass"]
    assert len(calls) == 1
    assert not (repo / ".dfs.toml").exists()
