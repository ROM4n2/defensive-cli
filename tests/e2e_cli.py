"""Exercise the installed dfs-cli entry point and real Git hook dispatch."""
from __future__ import annotations

import json
import os
import pathlib
import shlex
import shutil
import subprocess
import sys

from conftest import git, init_git_repo, toml_array, write_dfs_toml


def _assert_exit(result: subprocess.CompletedProcess[str], expected: int = 0) -> None:
    assert result.returncode == expected, (
        f"{result.args!r} exited {result.returncode}, expected {expected}\n"
        f"stdout:\n{result.stdout}\nstderr:\n{result.stderr}"
    )


def _dfs(
    repo: pathlib.Path, *args: str, expected: int = 0, env: dict[str, str] | None = None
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
        timeout=60,
        check=False,
    )
    _assert_exit(result, expected)
    return result


def test_stop_rejects_a_stale_receipt_and_accepts_reverification(tmp_path: pathlib.Path) -> None:
    repo = init_git_repo(tmp_path / "receipt repo")
    write_dfs_toml(repo, command=[sys.executable, "-m", "pytest", "-q", "-p", "no:cacheprovider"])
    (repo / ".gitignore").write_bytes(b"__pycache__/\n")
    (repo / "test_behavior.py").write_bytes(
        b"from pathlib import Path\n\n"
        b"def test_positive_value():\n"
        b"    assert int(Path('value.txt').read_text()) > 0\n"
    )
    _assert_exit(git(repo, "add", ".dfs.toml", ".gitignore", "test_behavior.py"))
    _assert_exit(git(repo, "commit", "-m", "set up the real test suite"))

    value = repo / "value.txt"
    value.write_bytes(b"1\n")
    assert "1 passed" in _dfs(repo, "run").stdout
    stop = ("check", "--mode", "stop")
    _dfs(repo, *stop)

    value.write_bytes(b"2\n")
    stale = _dfs(repo, *stop, expected=1)
    assert "does not match the last verified tree" in stale.stderr
    assert "[NEXT]" in stale.stderr and "dfs-cli run" in stale.stderr

    assert "1 passed" in _dfs(repo, "run").stdout
    _dfs(repo, *stop)


def test_install_keeps_legacy_hooks_running_on_real_commits(tmp_path: pathlib.Path) -> None:
    repo = init_git_repo(tmp_path / "hook migration repo")
    hooks = repo / ".githooks"
    hooks.mkdir()
    # Simulate a v4.1 working copy with a displaced custom hook and a retired DFS wrapper.
    scripts = {
        "pre-commit": b"#!/usr/bin/env sh\n# repo-hook-version: 8\nexit 99\n",
        "pre-commit.adopted": (
            b"#!/usr/bin/env sh\n"
            b"printf 'adopted\\n' > .git/adopted-ran\n"
            b"test ! -f .git/reject-commit\n"
        ),
        "commit-msg": b'#!/usr/bin/env sh\ncat "$1" > .git/forwarded-message\n',
    }
    for name, body in scripts.items():
        hook = hooks / name
        hook.write_bytes(body)
        hook.chmod(0o755)
    _assert_exit(git(repo, "config", "core.hooksPath", ".githooks"))

    _dfs(repo, "install")
    _dfs(repo, "install")
    message = "exercise real installed hooks"
    (repo / "example.txt").write_bytes(b"first change\n")
    _assert_exit(git(repo, "add", "example.txt"))
    _assert_exit(git(repo, "commit", "-m", message))
    assert (repo / ".git" / "adopted-ran").read_text(encoding="utf-8").strip() == "adopted"
    assert (repo / ".git" / "forwarded-message").read_text(encoding="utf-8").strip() == message

    head = git(repo, "rev-parse", "HEAD").stdout
    (repo / ".git" / "reject-commit").touch()
    (repo / "example.txt").write_bytes(b"second change\n")
    _assert_exit(git(repo, "add", "example.txt"))
    _assert_exit(git(repo, "commit", "-m", "upstream hook vetoes this"), expected=1)
    assert git(repo, "rev-parse", "HEAD").stdout == head


def test_installed_claude_stop_command_retries_then_reports_a_blocker(
    tmp_path: pathlib.Path,
) -> None:
    repo = init_git_repo(tmp_path / "claude hook repo")
    write_dfs_toml(repo, command=[sys.executable, "-c", "print('1 passed')"])
    _dfs(repo, "install", "--agent", "claude")
    settings = repo / ".claude" / "settings.json"
    command = json.loads(settings.read_bytes())["hooks"]["Stop"][0]["hooks"][0]["command"]
    hook_args = shlex.split(command)[1:]
    _assert_exit(git(repo, "add", ".dfs.toml", ".claude/settings.json"))
    _assert_exit(git(repo, "commit", "-m", "wire Claude Stop"))
    assert _dfs(repo, *hook_args).stdout == ""

    file = repo / "value.txt"
    file.write_bytes(b"first tree\n")
    _dfs(repo, "run")
    file.write_bytes(b"unverified tree\n")
    blocked = json.loads(_dfs(repo, *hook_args).stdout)
    assert blocked["decision"] == "block"
    assert "does not match the last verified tree" in blocked["reason"]
    assert "attempt 1/3" in blocked["reason"]
    _dfs(repo, "run")
    assert _dfs(repo, *hook_args).stdout == ""

    file.write_bytes(b"still unverified\n")
    for attempt in (1, 2):
        blocked = json.loads(_dfs(repo, *hook_args).stdout)
        assert blocked["decision"] == "block"
        assert f"attempt {attempt}/3" in blocked["reason"]
    exhausted = json.loads(_dfs(repo, *hook_args).stdout)
    assert exhausted["continue"] is False
    assert "decision" not in exhausted
    assert "3 consecutive blocks" in exhausted["stopReason"]
    assert exhausted["systemMessage"] == exhausted["stopReason"]

    (repo / ".dfs.toml").write_bytes(b"[invalid\n")
    bad_config = json.loads(_dfs(repo, *hook_args).stdout)
    assert bad_config["continue"] is False
    assert "not valid TOML" in bad_config["stopReason"]


def _acceptance_candidate(path: pathlib.Path) -> tuple[pathlib.Path, str]:
    builder = init_git_repo(path)
    pytest_cmd = [sys.executable, "-B", "-m", "pytest", "-q", "-p", "no:cacheprovider"]
    write_dfs_toml(
        builder,
        command=[*pytest_cmd, "test_quick.py"],
        extra="acceptance_command = " + toml_array([*pytest_cmd, "test_quick.py", "test_contract.py"]),
    )
    (builder / "labels.py").write_bytes(b"def label(items):\n    return items[0]\n")
    (builder / "test_quick.py").write_bytes(
        b"from labels import label\n\n"
        b"def test_nonempty():\n    assert label(['value']) == 'value'\n"
    )
    (builder / "test_contract.py").write_bytes(
        b"from labels import label\n\n"
        b"def test_empty():\n    assert label([]) == 'empty'\n"
    )
    _assert_exit(git(builder, "add", "."))
    _assert_exit(git(builder, "commit", "-m", "candidate with incomplete empty handling"))
    return builder, git(builder, "rev-parse", "HEAD").stdout.strip()


def test_independent_acceptance_rejects_quick_only_and_stale_evidence(
    tmp_path: pathlib.Path,
) -> None:
    builder, candidate_a = _acceptance_candidate(tmp_path / "builder repo")
    assert "1 passed" in _dfs(builder, "run").stdout
    assert (builder / ".git" / "dfs-state.json").is_file()

    verifier = tmp_path / "verifier repo"
    _assert_exit(git(tmp_path, "clone", "--no-local", str(builder), str(verifier)))
    _assert_exit(git(verifier, "checkout", "--detach", candidate_a))
    assert git(verifier, "rev-parse", "HEAD").stdout.strip() == candidate_a
    assert git(verifier, "status", "--porcelain").stdout == ""
    receipt = verifier / ".git" / "dfs-state.json"
    assert not receipt.exists(), "the Builder's local receipt must not travel with its commit"

    needs_acceptance = ("check", "--require-acceptance")
    accept = ("run", "--acceptance")

    # The same candidate even passes a quick run in the independent checkout.
    assert "1 passed" in _dfs(verifier, "run").stdout
    assert "no acceptance receipt" in _dfs(verifier, *needs_acceptance, expected=1).stderr
    before_failed_acceptance = receipt.read_bytes()
    failed = _dfs(verifier, *accept, expected=1)
    assert "test_contract.py::test_empty" in failed.stdout
    assert receipt.read_bytes() == before_failed_acceptance
    assert "no acceptance receipt" in _dfs(verifier, *needs_acceptance, expected=1).stderr

    # Only the implementation changes. The same repository acceptance command now passes.
    for key, value in (("user.name", "Test User"), ("user.email", "test@example.invalid")):
        _assert_exit(git(verifier, "config", key, value))
    (verifier / "labels.py").write_bytes(b"def label(items):\n    return items[0] if items else 'empty'\n")
    _assert_exit(git(verifier, "add", "labels.py"))
    _assert_exit(git(verifier, "commit", "-m", "handle empty items"))
    candidate_b = git(verifier, "rev-parse", "HEAD").stdout.strip()
    assert candidate_b != candidate_a
    assert "2 passed" in _dfs(verifier, *accept).stdout
    _dfs(verifier, *needs_acceptance)

    # A later changed tree is not covered by the old acceptance, even after a new quick pass.
    (verifier / "labels.py").write_bytes(b"def label(items):\n    return items[0] if items else 'wrong'\n")
    _assert_exit(git(verifier, "add", "labels.py"))
    _assert_exit(git(verifier, "commit", "-m", "change the accepted behavior"))
    assert git(verifier, "rev-parse", "HEAD").stdout.strip() != candidate_b
    assert "1 passed" in _dfs(verifier, "run").stdout
    assert "no acceptance receipt" in _dfs(verifier, *needs_acceptance, expected=1).stderr


def test_installed_structure_delta_reports_the_added_finding(tmp_path: pathlib.Path) -> None:
    repo = init_git_repo(tmp_path / "structure repo")
    (repo / "old.py").write_bytes(b"def deferred():\n    pass\n")
    _assert_exit(git(repo, "add", "old.py"))
    _assert_exit(git(repo, "commit", "-m", "record existing debt"))
    base = git(repo, "rev-parse", "HEAD").stdout.strip()
    command = ("check", "--mode", "ci", "--only", "structure", "--structure-base", base)
    _dfs(repo, *command)

    (repo / "old.py").write_bytes(b"def deferred():\n    return 1\n")
    (repo / "added.py").write_bytes(b"def pending():\n    pass\n")
    _assert_exit(git(repo, "add", "-A"))
    _assert_exit(git(repo, "commit", "-m", "replace old debt with new debt"))
    result = _dfs(repo, *command, expected=1)
    assert "[STUB] added.py:1: pending()" in result.stderr and "old.py" not in result.stderr


def _install_go_shim(bin_dir: pathlib.Path, log_file: pathlib.Path) -> dict[str, str]:
    bin_dir.mkdir(parents=True, exist_ok=True)
    driver = bin_dir / "fake_go.py"
    driver.write_text(
        "import json, pathlib, sys\n"
        f"log = pathlib.Path({str(log_file)!r})\n"
        "prev = json.loads(log.read_text('utf-8')) if log.exists() else []\n"
        "prev.append(sys.argv[1:])\n"
        "log.write_text(json.dumps(prev), 'utf-8')\n"
        "print('ok  \\texample.com/demo\\t0.01s')\n",
        encoding="utf-8",
        newline="\n",
    )
    if os.name == "nt":
        shim = bin_dir / "go.cmd"
        shim.write_text(f'@"{sys.executable}" "{driver}" %*\n', encoding="utf-8", newline="\n")
    else:
        shim = bin_dir / "go"
        shim.write_text(f'#!/usr/bin/env sh\nexec "{sys.executable}" "{driver}" "$@"\n', encoding="utf-8", newline="\n")
        shim.chmod(0o755)
    env = os.environ.copy()
    env["PATH"] = f"{bin_dir}{os.pathsep}{env.get('PATH', '')}"
    return env


def test_go_targeted_run_normalizes_paths_and_preserves_full_receipt(tmp_path: pathlib.Path) -> None:
    repo = init_git_repo(tmp_path / "go e2e repo")
    (repo / "go.mod").write_bytes(b"module example.com/demo\n\ngo 1.22\n")
    (repo / "main_test.go").write_bytes(b"package demo\n")
    mem = repo / "internal" / "memory"
    mem.mkdir(parents=True)
    (mem / "store_test.go").write_bytes(b"package memory\n")
    _assert_exit(git(repo, "add", "."))
    _assert_exit(git(repo, "commit", "-m", "seed go module"))

    log_file = tmp_path / "go_argv.json"
    env = _install_go_shim(tmp_path / "bin", log_file)
    (repo / "dirty.txt").write_bytes(b"pending change\n")

    _dfs(repo, "run", "internal/memory", env=env)
    _dfs(repo, "run", "./internal/memory/...", env=env)
    _dfs(repo, "run", r".\internal\memory\store_test.go", env=env)
    _dfs(repo, "run", "../outside", expected=1, env=env)
    assert not (repo / ".git" / "dfs-state.json").exists()
    _dfs(repo, "check", "--mode", "stop", expected=1, env=env)

    _dfs(repo, "run", env=env)
    receipt = repo / ".git" / "dfs-state.json"
    full_bytes = receipt.read_bytes()
    assert json.loads(full_bytes)["target"] == "all"
    _dfs(repo, "check", "--mode", "stop", env=env)

    _dfs(repo, "run", "internal/memory", env=env)
    assert receipt.read_bytes() == full_bytes
    _dfs(repo, "check", "--mode", "stop", env=env)

    (repo / "dirty.txt").write_bytes(b"second change\n")
    _dfs(repo, "run", "./...", env=env)
    assert json.loads(receipt.read_bytes())["target"] == "./..."
    _dfs(repo, "check", "--mode", "stop", env=env)

    assert json.loads(log_file.read_text(encoding="utf-8")) == [
        ["test", "./internal/memory"],
        ["test", "./internal/memory/..."],
        ["test", "./internal/memory"],
        ["test", "./..."],
        ["test", "./internal/memory"],
        ["test", "./..."],
    ]
