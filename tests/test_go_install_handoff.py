"""PR6 contract tests: Go `install` and `handoff` parity with the frozen v4.5.0 oracle.

Each scenario builds an independent temporary Git repository and runs the frozen oracle or
the built Go candidate serially. The oracle is loaded from its isolated environment; the
checkout `src/` is never imported. Outputs are compared after substituting temporary repo
paths, so both implementations must agree on files, Git state, exit codes and messages.
The intentional Pi protocol change (#72) is the sole template-byte exception: each
implementation must print and install its own exact versioned template, while all
other install outputs and Git effects still agree.
"""
from __future__ import annotations

import hashlib
import json
import os
import pathlib
import shutil
import subprocess
import tarfile

import pytest

from conftest import _isolated_git_env

ROOT = pathlib.Path(__file__).resolve().parents[1]
GO_DIR = ROOT / "go"
ORACLE_VERSION = "4.5.0"
ORACLE_WHEEL_SHA256 = "59200a83df37ce36d2647b41ddeef312118b62e55906e7c8ff265b346f3ec2fc"
HANDOFF = pathlib.Path(".dfs") / "handoff.md"
HANDOFF_PREV = pathlib.Path(".dfs") / "handoff.prev.md"
STOP_COMMAND = "dfs-cli check --mode stop --claude-hook"
# Git blob identity of src/dfs_cli/data/hooks/pi-stop.ts at frozen tag v4.5.0.
ORACLE_PI_TEMPLATE_BLOB = "8e7842eae06085c1ead1c67500f90e2cdb3e70bc"
DETERMINISTIC_GIT_ENV = {
    "GIT_AUTHOR_NAME": "Test User",
    "GIT_AUTHOR_EMAIL": "test@example.invalid",
    "GIT_COMMITTER_NAME": "Test User",
    "GIT_COMMITTER_EMAIL": "test@example.invalid",
    "GIT_AUTHOR_DATE": "2020-01-01T00:00:00+0000",
    "GIT_COMMITTER_DATE": "2020-01-01T00:00:00+0000",
}


# ---------------------------------------------------------------------------
# Binary / oracle fixtures
# ---------------------------------------------------------------------------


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
    base = tmp_path_factory.mktemp("oracle-install")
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
    out_dir = tmp_path_factory.mktemp("install-cli")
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


@pytest.fixture(scope="session")
def cli_bin(tmp_path_factory: pytest.TempPathFactory, go_binary: pathlib.Path) -> pathlib.Path:
    directory = tmp_path_factory.mktemp("dfs-cli-bin")
    target = directory / ("dfs-cli.exe" if os.name == "nt" else "dfs-cli")
    shutil.copy2(str(go_binary), str(target))
    target.chmod(0o755)
    return directory


def _cli_env(cli_bin: pathlib.Path) -> dict[str, str]:
    env = _strip_pythonpath(_isolated_git_env())
    env["PATH"] = str(cli_bin) + os.pathsep + env.get("PATH", "")
    env["PYTHONDONTWRITEBYTECODE"] = "1"
    return env


@pytest.fixture
def call(clis: dict[str, list[str]], cli_bin: pathlib.Path, tmp_path: pathlib.Path):
    env = _cli_env(cli_bin)

    def _call(kind: str, args: list[str], *, cwd: pathlib.Path | None = None):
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


# ---------------------------------------------------------------------------
# Repository / comparison helpers
# ---------------------------------------------------------------------------


def _write(path: pathlib.Path, text: str) -> pathlib.Path:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(text, encoding="utf-8", newline="\n")
    return path


def _write_bytes(path: pathlib.Path, data: bytes) -> pathlib.Path:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(data)
    return path


def _git(
    repo: pathlib.Path,
    *args: str,
    check: bool = True,
    extra_env: dict[str, str] | None = None,
    cli_bin: pathlib.Path | None = None,
) -> subprocess.CompletedProcess[str]:
    env = dict(_isolated_git_env())
    env.update(DETERMINISTIC_GIT_ENV)
    if cli_bin is not None:
        env["PATH"] = str(cli_bin) + os.pathsep + env.get("PATH", "")
    if extra_env:
        env.update(extra_env)
    proc = subprocess.run(
        ["git", "-C", str(repo), *args],
        env=env,
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
        check=False,
    )
    if check:
        assert proc.returncode == 0, f"git {args} failed:\n{proc.stdout}\n{proc.stderr}"
    return proc


def _init_repo(path: pathlib.Path, *, branch: str = "main", initial_commit: bool = True) -> pathlib.Path:
    path.mkdir(parents=True, exist_ok=True)
    _git(path, "init", "-b", branch)
    _git(path, "config", "user.name", "Test User")
    _git(path, "config", "user.email", "test@example.invalid")
    if initial_commit:
        _write(path / "README.md", "# Sample Repo\n")
        _git(path, "add", "README.md")
        _git(path, "commit", "-m", "chore: initial commit")
    return path


def _ignore_dfs(repo: pathlib.Path) -> None:
    exclude = repo / ".git" / "info" / "exclude"
    existing = exclude.read_text(encoding="utf-8") if exclude.exists() else ""
    exclude.parent.mkdir(parents=True, exist_ok=True)
    if ".dfs/" not in existing:
        exclude.write_text(existing + ".dfs/\n", encoding="utf-8", newline="\n")


def _norm(text: str, *roots: pathlib.Path) -> str:
    for root in roots:
        for variant in {root.as_posix(), str(root)}:
            text = text.replace(variant, "<ROOT>")
    return text.replace("\r\n", "\n")


def _both(
    call,
    tmp_path: pathlib.Path,
    name: str,
    build,
) -> dict[str, pathlib.Path]:
    repos: dict[str, pathlib.Path] = {}
    for kind in ("py", "go"):
        repo = _init_repo(tmp_path / kind / name)
        build(repo)
        repos[kind] = repo
    return repos


# ---------------------------------------------------------------------------
# install
# ---------------------------------------------------------------------------


def test_install_mounts_overlay_chains_upstream_and_is_idempotent(call, tmp_path: pathlib.Path) -> None:
    repos = _both(
        call,
        tmp_path,
        "overlay",
        lambda repo: (
            _write(repo / ".githooks" / "pre-commit", "#!/usr/bin/env sh\nexit 0\n"),
            _git(repo, "add", ".githooks/pre-commit"),
            _git(repo, "commit", "-m", "chore: upstream hook"),
        ),
    )
    results = {}
    for kind, repo in repos.items():
        rc, out, err = call(kind, ["install", "--target", str(repo)], cwd=repo)
        assert rc == 0, err
        assert err == ""
        hook = (repo / ".git" / "dfs-hooks" / "pre-commit").read_bytes()
        assert b"\r\n" not in hook
        text = hook.decode("utf-8")
        assert "check --mode pre-commit" in text
        assert "__UPSTREAM_HOOK__" not in text and "__DFS_CLI_BIN__" not in text
        assert _norm(text, repo).count(".githooks/pre-commit") >= 1
        hooks_path = _git(repo, "config", "--get", "core.hooksPath").stdout.strip()
        assert hooks_path == ".git/dfs-hooks"
        backup = _git(repo, "config", "--get", "dfs.hooksPathBackup", check=False)
        assert backup.returncode != 0
        assert _git(repo, "status", "--porcelain").stdout.strip() == ""
        assert not (repo / "scripts").exists()
        results[kind] = {
            "out": _norm(out, repo),
            "hook": _norm(text, repo),
            "exclude": (repo / ".git" / "info" / "exclude").read_bytes(),
            "attributes": (repo / ".git" / "info" / "attributes").read_bytes(),
        }

        rc2, out2, err2 = call(kind, ["install", "--target", str(repo)], cwd=repo)
        assert rc2 == 0 and err2 == ""
        assert (repo / ".git" / "dfs-hooks" / "pre-commit").read_bytes() == hook
        assert "core.hooksPath already .git/dfs-hooks" in out2
        assert "already carries all 2 private exclude(s)" in out2
        results[kind]["second_out"] = _norm(out2, repo)

    assert results["go"] == results["py"]


def test_install_records_previous_hooks_path_backup(call, tmp_path: pathlib.Path) -> None:
    def build(repo: pathlib.Path) -> None:
        _write(repo / ".githooks" / "pre-commit", "#!/usr/bin/env sh\nexit 0\n")
        _git(repo, "add", ".githooks/pre-commit")
        _git(repo, "commit", "-m", "chore: upstream hook")
        _git(repo, "config", "--local", "core.hooksPath", ".githooks")

    repos = _both(call, tmp_path, "backup", build)
    outputs = {}
    for kind, repo in repos.items():
        rc, out, err = call(kind, ["install", "--target", str(repo)], cwd=repo)
        assert rc == 0, err
        assert ".githooks -> .git/dfs-hooks" in out
        assert _git(repo, "config", "--get", "dfs.hooksPathBackup").stdout.strip() == ".githooks"
        outputs[kind] = _norm(out, repo)
    assert outputs["go"] == outputs["py"]


def test_go_install_blocks_when_hooks_path_write_fails(call, cli_bin, tmp_path: pathlib.Path) -> None:
    """Intentional difference from v4.5.0 (#56): a failed core.hooksPath write blocks.

    Reproducer: hold `.git/config.lock` in a temporary repository and run
    `install --agent none`. v4.5.0 ignores the `git config` exit status, prints
    `[OK] core.hooksPath: ...` and exits 0 while `core.hooksPath` stays unset, so
    commits never invoke the hook. The Go candidate must fail with one [BLOCK] and
    one [NEXT] line, preserve the previous config, and recover after the lock clears.
    """
    repo = _init_repo(tmp_path / "go" / "hookspath_lock")
    _git(repo, "config", "--local", "core.hooksPath", ".githooks")
    lock = _write_bytes(repo / ".git" / "config.lock", b"")

    rc, out, err = call("go", ["install", "--target", str(repo)], cwd=repo)
    assert rc == 1
    lines = _norm(err, repo).splitlines()
    assert len(lines) == 2, lines
    assert lines[0].startswith("[BLOCK] install: setting core.hooksPath: "), lines
    assert lines[1] == "[NEXT] fix the repository state above, then re-run `dfs-cli install`."
    assert "[OK] core.hooksPath" not in out
    assert _git(repo, "config", "--get", "core.hooksPath").stdout.strip() == ".githooks"
    assert _git(repo, "config", "--get", "dfs.hooksPathBackup", check=False).returncode != 0

    lock.unlink()
    rc, out, err = call("go", ["install", "--target", str(repo)], cwd=repo)
    assert rc == 0 and err == ""
    assert "core.hooksPath: .githooks -> .git/dfs-hooks" in out
    assert _git(repo, "config", "--get", "core.hooksPath").stdout.strip() == ".git/dfs-hooks"
    assert _git(repo, "config", "--get", "dfs.hooksPathBackup").stdout.strip() == ".githooks"

    rc, out, err = call("go", ["install", "--target", str(repo)], cwd=repo)
    assert rc == 0 and err == ""
    assert "core.hooksPath already .git/dfs-hooks" in out

    _write(repo / "notes.txt", "hello\n")
    _git(repo, "add", "notes.txt")
    good = _git(repo, "commit", "-m", "chore: add notes", check=False, cli_bin=cli_bin)
    assert good.returncode == 0, f"go commit failed:\n{good.stdout}\n{good.stderr}"
    _write(repo / "bad.txt", "<<<<<<< HEAD\nconflict\n=======\nother\n>>>>>>> branch\n")
    _git(repo, "add", "bad.txt")
    blocked = _git(repo, "commit", "-m", "chore: conflict", check=False, cli_bin=cli_bin)
    assert blocked.returncode != 0


def test_install_chains_adopted_upstream_forwards_hooks_and_skips_scaffold(call, tmp_path: pathlib.Path) -> None:
    def build(repo: pathlib.Path) -> None:
        hooks = repo / ".githooks"
        _write(hooks / "pre-commit.adopted", "#!/usr/bin/env sh\nexit 0\n")
        _write(hooks / "pre-push", "#!/usr/bin/env sh\nexit 0\n")
        _write(hooks / "pre-commit", "#!/usr/bin/env sh\n# repo-hook-version: 8\nexit 0\n")

    repos = _both(call, tmp_path, "adopted", build)
    results = {}
    for kind, repo in repos.items():
        rc, out, err = call(kind, ["install", "--target", str(repo)], cwd=repo)
        assert rc == 0, err
        hook = (repo / ".git" / "dfs-hooks" / "pre-commit").read_text(encoding="utf-8")
        assert "pre-commit.adopted" in _norm(hook, repo)
        assert "repo-hook-version" not in hook
        assert "forwarding .githooks/pre-push" in out
        forwarder = repo / ".git" / "dfs-hooks" / "pre-push"
        assert forwarder.is_file()
        assert "pre-push" in _norm(forwarder.read_text(encoding="utf-8"), repo)
        results[kind] = {
            "out": _norm(out, repo),
            "hook": _norm(hook, repo),
            "forwarder": _norm(forwarder.read_text(encoding="utf-8"), repo),
        }
    assert results["go"] == results["py"]


def _assert_versioned_pi_template(kind: str, body: bytes) -> None:
    """Check exact artifact bytes, not identical bytes across incompatible protocols."""
    assert b"\r\n" not in body
    if kind == "py":
        framed = f"blob {len(body)}\0".encode("ascii") + body
        assert hashlib.sha1(framed, usedforsecurity=False).hexdigest() == ORACLE_PI_TEMPLATE_BLOB
        assert b'"--claude-hook"' in body and b'"--pi-hook"' not in body
    else:
        assert kind == "go"
        expected = (GO_DIR / "internal" / "install" / "templates" / "pi-stop.ts").read_text(encoding="utf-8")
        assert body == expected.encode("utf-8")
        assert b'"--pi-hook"' in body and b'"--claude-hook"' not in body
        assert b"dfs-stop/1" in body


def test_install_dry_run_and_print_never_write(call, tmp_path: pathlib.Path) -> None:
    def build(repo: pathlib.Path) -> None:
        _write(repo / ".githooks" / "pre-push", "#!/usr/bin/env sh\nexit 0\n")
        _write(repo / ".claude" / "settings.json", json.dumps({"model": "opus"}))

    repos = _both(call, tmp_path, "dry", build)
    results = {}
    for kind, repo in repos.items():
        before_settings = (repo / ".claude" / "settings.json").read_bytes()
        rc, out, err = call(kind, ["install", "--target", str(repo), "--agent", "claude", "--dry-run"], cwd=repo)
        assert rc == 0, err
        assert "[DRY]" in out
        assert not (repo / ".git" / "dfs-hooks").exists()
        assert _git(repo, "config", "--get", "core.hooksPath", check=False).returncode != 0
        assert (repo / ".claude" / "settings.json").read_bytes() == before_settings
        exclude = repo / ".git" / "info" / "exclude"
        assert not exclude.exists() or ".dfs/" not in exclude.read_text(encoding="utf-8")

        rc_print, out_print, err_print = call(kind, ["install", "--target", str(repo), "--print"], cwd=repo)
        assert rc_print == 0 and err_print == ""
        payload = json.loads(out_print)
        commands = [hook["command"] for entry in payload["hooks"]["Stop"] for hook in entry["hooks"]]
        assert commands == [STOP_COMMAND]
        assert not (repo / ".git" / "dfs-hooks").exists()

        rc_pi, out_pi, err_pi = call(kind, ["install", "--target", str(repo), "--agent", "pi", "--print"], cwd=repo)
        assert rc_pi == 0 and err_pi == ""
        assert out_pi.startswith("// Managed by dfs-cli: Pi stop adapter\n")
        assert "agent_before_settle" in out_pi and "MAX_RETRIES = 3" in out_pi
        assert "\r\n" not in out_pi
        _assert_versioned_pi_template(kind, out_pi.encode("utf-8"))
        assert not (repo / ".pi" / "extensions" / "dfs-cli.ts").exists()
        assert not (repo / ".git" / "dfs-hooks").exists()
        assert _git(repo, "config", "--get", "core.hooksPath", check=False).returncode != 0
        assert (repo / ".claude" / "settings.json").read_bytes() == before_settings
        assert not exclude.exists() or ".dfs/" not in exclude.read_text(encoding="utf-8")
        results[kind] = {"dry": _norm(out, repo), "print": out_print}

    plain = tmp_path / "plain_print"
    plain.mkdir()
    for kind in ("py", "go"):
        rc, out, err = call(kind, ["install", "--target", str(plain), "--print"], cwd=plain)
        assert rc == 0 and err == ""
        assert out == results["py"]["print"]
    assert results["go"] == results["py"]


def _check_claude_migration(call, kind: str, repo: pathlib.Path) -> dict[str, object]:
    settings = repo / ".claude" / "settings.json"
    before = settings.read_bytes()
    dry = call(kind, ["install", "--target", str(repo), "--agent", "claude", "--dry-run"], cwd=repo)
    assert dry[0] == 0 and dry[2] == ""
    assert settings.read_bytes() == before

    rc, out, err = call(kind, ["install", "--target", str(repo), "--agent", "claude"], cwd=repo)
    assert rc == 0 and err == ""
    payload = json.loads(settings.read_text(encoding="utf-8"))
    assert payload["model"] == "opus" and payload["label"] == "设置"
    stop_entries = payload["hooks"]["Stop"]
    assert len(stop_entries) == 1
    hooks = stop_entries[0]["hooks"]
    assert hooks[0] == {"type": "command", "command": "echo dfs-cli check --mode stop"}
    assert hooks[1] == {"type": "command", "command": STOP_COMMAND, "timeout": 9}
    first_bytes = settings.read_bytes()

    rc2, out2, err2 = call(kind, ["install", "--target", str(repo), "--agent", "claude"], cwd=repo)
    assert rc2 == 0 and err2 == ""
    assert "Stop hook already wired" in out2
    assert settings.read_bytes() == first_bytes
    return {
        "dry_out": _norm(dry[1], repo),
        "out": _norm(out, repo),
        "second_out": _norm(out2, repo),
        "payload": payload,
    }


def test_install_claude_settings_migration_and_idempotency(call, tmp_path: pathlib.Path) -> None:
    legacy_settings = {
        "model": "opus",
        "label": "设置",
        "hooks": {
            "Stop": [
                {
                    "matcher": "",
                    "hooks": [
                        {"type": "command", "command": "echo dfs-cli check --mode stop"},
                        {"type": "command", "command": "dfs-cli check --mode stop", "timeout": 9},
                    ],
                }
            ]
        },
    }

    def build(repo: pathlib.Path) -> None:
        _write(repo / ".claude" / "settings.json", json.dumps(legacy_settings, ensure_ascii=False))

    repos = _both(call, tmp_path, "claude", build)
    results = {kind: _check_claude_migration(call, kind, repo) for kind, repo in repos.items()}
    assert results["go"] == results["py"]


def _assert_claude_invalid_settings(call, kind: str, tmp_path: pathlib.Path) -> None:
    broken = _init_repo(tmp_path / kind / "broken_claude")
    _write(broken / ".claude" / "settings.json", "{not json")
    rc, _, err = call(kind, ["install", "--target", str(broken), "--agent", "claude"], cwd=broken)
    assert rc == 1
    lines = _norm(err, broken).splitlines()
    assert lines[0].startswith("[BLOCK] install: <ROOT>/.claude/settings.json is not valid JSON:")
    assert lines[1] == "[NEXT] fix the repository state above, then re-run `dfs-cli install`."

    wrong_hooks = _init_repo(tmp_path / kind / "wrong_hooks")
    _write(wrong_hooks / ".claude" / "settings.json", json.dumps({"hooks": []}))
    rc, _, err = call(kind, ["install", "--target", str(wrong_hooks), "--agent", "claude"], cwd=wrong_hooks)
    assert rc == 1 and "is not valid JSON" not in err and "'hooks' must be an object" in err

    wrong_stop = _init_repo(tmp_path / kind / "wrong_stop")
    _write(wrong_stop / ".claude" / "settings.json", json.dumps({"hooks": {"Stop": {}}}))
    rc, _, err = call(kind, ["install", "--target", str(wrong_stop), "--agent", "claude"], cwd=wrong_stop)
    assert rc == 1 and "'hooks.Stop' must be an array" in err


def test_install_claude_fresh_and_invalid_settings(call, tmp_path: pathlib.Path) -> None:
    for kind in ("py", "go"):
        fresh = _init_repo(tmp_path / kind / "fresh_claude")
        rc, _, err = call(kind, ["install", "--target", str(fresh), "--agent", "claude"], cwd=fresh)
        assert rc == 0, err
        payload = json.loads((fresh / ".claude" / "settings.json").read_text(encoding="utf-8"))
        commands = [hook["command"] for entry in payload["hooks"]["Stop"] for hook in entry["hooks"]]
        assert commands == [STOP_COMMAND]
        _assert_claude_invalid_settings(call, kind, tmp_path)


def test_install_pi_extension_exclude_idempotency_and_refusal(call, tmp_path: pathlib.Path) -> None:
    def build(repo: pathlib.Path) -> None:
        _write(repo / ".pi" / "extensions" / "custom.ts", "// custom extension\n")
        _git(repo, "add", ".pi/extensions/custom.ts")
        _git(repo, "commit", "-m", "chore: custom extension")

    repos = _both(call, tmp_path, "pi", build)
    results = {}
    for kind, repo in repos.items():
        target = repo / ".pi" / "extensions" / "dfs-cli.ts"
        dry_rc, dry_out, dry_err = call(kind, ["install", "--target", str(repo), "--agent", "pi", "--dry-run"], cwd=repo)
        assert dry_rc == 0 and dry_err == ""
        assert "would write Pi extension" in dry_out
        assert not target.exists() and not (repo / ".git" / "dfs-hooks").exists()
        assert _git(repo, "check-ignore", ".pi/extensions/dfs-cli.ts", check=False).returncode != 0

        rc, out, err = call(kind, ["install", "--target", str(repo), "--agent", "pi"], cwd=repo)
        assert rc == 0 and err == ""
        body = target.read_bytes()
        assert body.startswith(b"// Managed by dfs-cli: Pi stop adapter\n") and b"\r\n" not in body
        assert b"agent_before_settle" in body and b"MAX_RETRIES = 3" in body
        assert b"let retried = false" not in body
        _assert_versioned_pi_template(kind, body)
        assert (repo / ".git" / "dfs-hooks" / "pre-commit").exists()
        assert not (repo / ".claude").exists()
        assert _git(repo, "check-ignore", ".pi/extensions/dfs-cli.ts").returncode == 0
        assert _git(repo, "check-ignore", ".pi/extensions/custom.ts", check=False).returncode != 0
        assert (repo / ".pi" / "extensions" / "custom.ts").read_text(encoding="utf-8") == "// custom extension\n"
        assert _git(repo, "status", "--porcelain").stdout.strip() == ""

        rc2, out2, err2 = call(kind, ["install", "--target", str(repo), "--agent", "pi"], cwd=repo)
        assert rc2 == 0 and err2 == ""
        assert "already wired" in out2
        assert target.read_bytes() == body
        results[kind] = {
            "dry_out": _norm(dry_out, repo),
            "out": _norm(out, repo),
            "second_out": _norm(out2, repo),
            "exclude": (repo / ".git" / "info" / "exclude").read_bytes(),
        }
    assert results["go"] == results["py"]

    for kind in ("py", "go"):
        refused = _init_repo(tmp_path / kind / "pi_refused")
        target = _write(refused / ".pi" / "extensions" / "dfs-cli.ts", "// my extension")
        rc, _, err = call(kind, ["install", "--target", str(refused), "--agent", "pi"], cwd=refused)
        assert rc == 1
        assert "will not overwrite" in err
        assert "[NEXT]" in err
        assert not (refused / ".git" / "dfs-hooks").exists()
        assert target.read_text(encoding="utf-8") == "// my extension"


def test_install_outside_git_blocks_identically(call, tmp_path: pathlib.Path) -> None:
    outputs = {}
    for kind in ("py", "go"):
        plain = tmp_path / kind / "plain"
        plain.mkdir(parents=True)
        rc, out, err = call(kind, ["install", "--target", str(plain)], cwd=plain)
        assert rc == 1 and out == ""
        lines = _norm(err, plain).splitlines()
        assert len(lines) == 2
        assert lines[0] == "[BLOCK] install: <ROOT> is not a Git repository"
        assert lines[1] == "[NEXT] fix the repository state above, then re-run `dfs-cli install`."
        outputs[kind] = lines
    assert outputs["go"] == outputs["py"]


def test_install_real_git_hook_runs_dfs_cli_and_upstream(call, cli_bin, tmp_path: pathlib.Path) -> None:
    for kind in ("py", "go"):
        repo = _init_repo(tmp_path / kind / "hook_repo")
        upstream = _write(
            repo / ".githooks" / "pre-commit",
            "#!/usr/bin/env sh\nprintf 'ran\\n' >> upstream.marker\n",
        )
        assert upstream.is_file()
        _git(repo, "add", ".githooks/pre-commit")
        _git(repo, "commit", "-m", "chore: add upstream hook")
        rc, _, err = call(kind, ["install", "--target", str(repo)], cwd=repo)
        assert rc == 0, err

        _write(repo / "notes.txt", "hello\n")
        _git(repo, "add", "notes.txt")
        good = _git(repo, "commit", "-m", "chore: add notes", check=False, cli_bin=cli_bin)
        assert good.returncode == 0, f"{kind} commit failed:\n{good.stdout}\n{good.stderr}"
        marker = repo / "upstream.marker"
        assert marker.is_file() and marker.read_text(encoding="utf-8") == "ran\n"

        _write(repo / "bad.txt", "<<<<<<< HEAD\nconflict\n=======\nother\n>>>>>>> branch\n")
        _git(repo, "add", "bad.txt")
        blocked = _git(repo, "commit", "-m", "chore: conflict", check=False, cli_bin=cli_bin)
        assert blocked.returncode != 0
        assert marker.read_text(encoding="utf-8") == "ran\n"
        _git(repo, "reset", "-q", "--", "bad.txt")
        (repo / "bad.txt").unlink()


def test_install_target_precedence_and_pi_root_reset(call, tmp_path: pathlib.Path) -> None:
    for kind in ("py", "go"):
        base = tmp_path / kind / "precedence"
        repo_a = _init_repo(base / "a")
        repo_b = _init_repo(base / "b")
        sub = repo_a / "sub"
        sub.mkdir()
        rc, _, err = call(kind, ["-C", str(repo_a), "install", "--target", str(repo_b)], cwd=base)
        assert rc == 0, err
        assert (repo_b / ".git" / "dfs-hooks" / "pre-commit").exists()
        assert not (repo_a / ".git" / "dfs-hooks").exists()
        rc, _, err = call(kind, ["-C", str(repo_a), "install", "--agent", "pi"], cwd=base)
        assert rc == 0, err
        assert (repo_a / ".git" / "dfs-hooks" / "pre-commit").exists()
        rc, _, err = call(kind, ["install", "--target", str(sub), "--agent", "pi"], cwd=base)
        assert rc == 0, err
        assert (repo_a / ".pi" / "extensions" / "dfs-cli.ts").exists()
        assert not (sub / ".pi").exists()


# ---------------------------------------------------------------------------
# handoff
# ---------------------------------------------------------------------------


def test_handoff_rotate_and_verify_parity(call, tmp_path: pathlib.Path) -> None:
    results = {}
    for kind in ("py", "go"):
        repo = _init_repo(tmp_path / kind / "handoff_repo")
        _ignore_dfs(repo)
        results[kind] = {"repo": repo}

    for kind in ("py", "go"):
        repo = results[kind]["repo"]
        sha = _git(repo, "rev-parse", "HEAD").stdout.strip()
        rc, out, err = call(kind, ["handoff", "rotate", "--target", str(repo)], cwd=repo)
        assert rc == 0 and err == ""
        assert out == f"head_sha: {sha}\nbranch: main\nrotated: false\n"
        handoff = repo / HANDOFF
        assert handoff.read_text(encoding="utf-8") == f"---\nhead_sha: {sha}\nbranch: main\n---\n"
        results[kind]["rotate_header"] = handoff.read_bytes()

        verify_rc, verify_out, verify_err = call(kind, ["handoff", "verify", "--target", str(repo)], cwd=repo)
        assert verify_rc == 0 and verify_err == ""
        assert verify_out == f"[PASS] handoff verify: .dfs/handoff.md (head_sha={sha[:10]}, branch=main, ignored=true).\n"
        results[kind]["rotate_out"] = out
        results[kind]["verify_out"] = verify_out

        rotate_json_rc, rotate_json_out, rotate_json_err = call(
            kind, ["handoff", "rotate", "--target", str(repo), "--json"], cwd=repo
        )
        assert rotate_json_rc == 0 and rotate_json_err == ""
        payload = json.loads(rotate_json_out)
        assert set(payload) == {"head_sha", "branch", "rotated", "handoff_path", "prev_path"}
        assert payload == {
            "head_sha": sha,
            "branch": "main",
            "rotated": True,
            "handoff_path": ".dfs/handoff.md",
            "prev_path": ".dfs/handoff.prev.md",
        }
        results[kind]["rotate_json"] = payload

        handoff.write_text(handoff.read_text(encoding="utf-8") + "# Handoff body\n", encoding="utf-8", newline="\n")
        rc_prev, out_prev, err_prev = call(kind, ["handoff", "rotate", "--target", str(repo), "--json"], cwd=repo)
        assert rc_prev == 0 and err_prev == ""
        assert json.loads(out_prev)["rotated"] is True
        assert "# Handoff body" in (repo / HANDOFF_PREV).read_text(encoding="utf-8")
        results[kind]["prev_contains_body"] = True

    for key in ("rotate_out", "verify_out", "rotate_header", "rotate_json", "prev_contains_body"):
        assert results["go"][key] == results["py"][key], key


def _handoff_verify_ignored_drift_modes(call, kind: str, repo: pathlib.Path, sha: str) -> None:
    rc, _, _ = call(kind, ["handoff", "rotate", "--target", str(repo)], cwd=repo)
    assert rc == 0
    rc_v, _, err_v = call(kind, ["handoff", "verify", "--target", str(repo)], cwd=repo)
    assert rc_v == 1 and "is not ignored by git" in err_v and "[NEXT]" in err_v

    _ignore_dfs(repo)
    rc_v, out_v, err_v = call(kind, ["handoff", "verify", "--target", str(repo)], cwd=repo)
    assert rc_v == 0 and err_v == "" and "[PASS] handoff verify:" in out_v

    _git(repo, "add", "-f", HANDOFF.as_posix())
    rc_t, _, err_t = call(kind, ["handoff", "verify", "--target", str(repo)], cwd=repo)
    assert rc_t == 1 and "is tracked by git" in err_t and "[NEXT]" in err_t
    _git(repo, "reset", "-q", "--", HANDOFF.as_posix())

    handoff = repo / HANDOFF
    handoff.write_text("---\nhead_sha: deadbee\nbranch: main\n---\n", encoding="utf-8", newline="\n")
    rc_s, _, err_s = call(kind, ["handoff", "verify", "--target", str(repo)], cwd=repo)
    assert rc_s == 1 and "head_sha mismatch: handoff=deadbee live=" + sha in err_s

    _git(repo, "checkout", "-b", "feat/other")
    handoff.write_text(f"---\nhead_sha: {sha}\nbranch: main\n---\n", encoding="utf-8", newline="\n")
    rc_b, _, err_b = call(kind, ["handoff", "verify", "--target", str(repo)], cwd=repo)
    assert rc_b == 1 and "branch mismatch: handoff=main live=feat/other" in err_b

    handoff.write_text(f"---\nhead_sha: {sha[:7]}\nbranch: feat/other\n---\n", encoding="utf-8", newline="\n")
    rc_short, out_short, err_short = call(kind, ["handoff", "verify", "--target", str(repo)], cwd=repo)
    assert rc_short == 0 and err_short == "" and f"head_sha={sha[:7]}" in out_short

    handoff.write_text("x\n", encoding="utf-8", newline="\n")
    rc_bad, _, err_bad = call(kind, ["handoff", "verify", "--target", str(repo)], cwd=repo)
    assert rc_bad == 1
    assert "missing 'head_sha' in frontmatter" in err_bad
    assert "missing 'branch' in frontmatter" in err_bad

    handoff.unlink()
    rc_missing, _, err_missing = call(kind, ["handoff", "verify", "--target", str(repo)], cwd=repo)
    assert rc_missing == 1
    assert err_missing == (
        "[BLOCK] handoff verify: missing .dfs/handoff.md.\n"
        "[NEXT] run `dfs-cli handoff rotate` to scaffold it.\n"
    )


def _handoff_verify_detached_modes(call, kind: str, repo: pathlib.Path, sha: str) -> None:
    _git(repo, "checkout", "--detach", sha)
    rc_det, out_det, err_det = call(kind, ["handoff", "rotate", "--target", str(repo), "--json"], cwd=repo)
    assert rc_det == 0 and err_det == "" and json.loads(out_det)["branch"] == "detached"
    rc_dv, _, err_dv = call(kind, ["handoff", "verify", "--target", str(repo)], cwd=repo)
    assert rc_dv == 0 and err_dv == ""

    handoff = repo / HANDOFF
    handoff.write_text(f"---\nhead_sha: {sha}\nbranch: DETACHED\n---\n", encoding="utf-8", newline="\n")
    rc_alias, _, err_alias = call(kind, ["handoff", "verify", "--target", str(repo)], cwd=repo)
    assert rc_alias == 0 and err_alias == ""

    handoff.write_text(f"---\nhead_sha: {sha}\nbranch: main\n---\n", encoding="utf-8", newline="\n")
    rc_drift, _, err_drift = call(kind, ["handoff", "verify", "--target", str(repo)], cwd=repo)
    assert rc_drift == 1 and "branch mismatch: handoff=main live=DETACHED" in err_drift


def _handoff_outside_repo_blocks(call, kind: str, base: pathlib.Path) -> None:
    plain = base / "handoff_plain"
    plain.mkdir()
    for action in ("rotate", "verify"):
        rc_out, _, err_out = call(kind, ["handoff", action, "--target", str(plain)], cwd=plain)
        assert rc_out == 1
        assert f"[BLOCK] handoff {action}: requires a valid git repository." in err_out
        assert "[NEXT] run it from the repository root (or pass --target)." in err_out
    file_target = _write(plain / "file.txt", "x\n")
    rc_file, _, err_file = call(kind, ["handoff", "rotate", "--target", str(file_target)], cwd=plain)
    assert rc_file == 1 and "requires a valid git repository" in err_file


def test_handoff_verify_ignored_and_drift_modes_match_oracle(call, tmp_path: pathlib.Path) -> None:
    for kind in ("py", "go"):
        repo = _init_repo(tmp_path / kind / "verify_modes")
        sha = _git(repo, "rev-parse", "HEAD").stdout.strip()
        _handoff_verify_ignored_drift_modes(call, kind, repo, sha)


def test_handoff_verify_detached_and_outside_repo(call, tmp_path: pathlib.Path) -> None:
    for kind in ("py", "go"):
        repo = _init_repo(tmp_path / kind / "detached_modes")
        sha = _git(repo, "rev-parse", "HEAD").stdout.strip()
        _ignore_dfs(repo)
        _handoff_verify_detached_modes(call, kind, repo, sha)
        _handoff_outside_repo_blocks(call, kind, tmp_path / kind)


def test_handoff_and_install_global_c_and_target_precedence(call, tmp_path: pathlib.Path) -> None:
    for kind in ("py", "go"):
        base = tmp_path / kind / "cwd"
        repo_a = _init_repo(base / "a")
        repo_b = _init_repo(base / "b")
        _ignore_dfs(repo_a)
        _ignore_dfs(repo_b)
        rc, out, err = call(kind, ["-C", str(repo_a), "handoff", "rotate"], cwd=base)
        assert rc == 0 and err == "" and "branch: main" in out
        assert (repo_a / HANDOFF).is_file() and not (repo_b / HANDOFF).exists()

        rc, out, err = call(kind, ["-C", str(repo_a), "handoff", "rotate", "--target", str(repo_b), "--json"], cwd=base)
        assert rc == 0 and err == ""
        assert json.loads(out)["rotated"] is False
        assert (repo_b / HANDOFF).is_file()
        assert "branch: main" in (repo_b / HANDOFF).read_text(encoding="utf-8")

        # --target . follows the global -C directory.
        rc, out, err = call(kind, ["-C", str(repo_a), "handoff", "rotate", "--target", ".", "--json"], cwd=base)
        assert rc == 0 and err == ""
        assert json.loads(out)["rotated"] is True

        rc, _, err = call(kind, ["-C", str(repo_a), "handoff", "verify"], cwd=base)
        assert rc == 0, err
        rc, _, err = call(kind, ["-C", str(repo_a), "handoff", "verify", "--target", str(repo_b)], cwd=base)
        assert rc == 0, err


def test_handoff_and_install_usage_surface(call, tmp_path: pathlib.Path) -> None:
    for kind in ("py", "go"):
        for args in (["handoff"], ["handoff", "bogus"], ["install", "--agent", "bogus"], ["install", "--bogus"]):
            rc, out, err = call(kind, args, cwd=tmp_path)
            assert rc == 1 and out == ""
            lines = err.splitlines()
            assert len(lines) == 2, lines
            assert lines[0].startswith("[BLOCK] bad usage: "), lines
            assert lines[1] == "[NEXT] run `dfs-cli --help`; commands are run / check / handoff / install."
        for args in (["handoff", "--help"], ["install", "--help"], ["handoff", "rotate", "--help"]):
            rc, out, err = call(kind, args, cwd=tmp_path)
            assert rc == 0 and err == "" and out.strip() != ""
