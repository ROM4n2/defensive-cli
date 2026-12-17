"""`dfs-cli install`: overlay hook mounting, zero vendoring, agent Stop hook wiring."""
from __future__ import annotations

import json
import pathlib

import pytest

from conftest import git, init_git_repo, run_cli_inproc


def _install(repo: pathlib.Path, capsys: pytest.CaptureFixture[str], *extra: str):
    return run_cli_inproc(["install", "--target", str(repo), *extra], capsys)


def _hook(repo: pathlib.Path) -> pathlib.Path:
    return repo / ".git" / "dfs-hooks" / "pre-commit"


def test_install_mounts_overlay_hook_and_chains_upstream(
    tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = init_git_repo(tmp_path / "install_repo")
    upstream = repo / ".githooks" / "pre-commit"
    upstream.parent.mkdir()
    upstream.write_bytes(b"#!/usr/bin/env sh\nexit 0\n")
    git(repo, "add", ".githooks/pre-commit")
    git(repo, "commit", "-m", "chore: upstream hook")

    rc, out, err = _install(repo, capsys)
    assert rc == 0, err
    assert "core.hooksPath" in out

    hook = _hook(repo)
    body = hook.read_bytes()
    assert b"\r\n" not in body
    text = body.decode("utf-8")
    assert "check --mode pre-commit" in text
    assert "__UPSTREAM_HOOK__" not in text and "__DFS_CLI_BIN__" not in text
    assert ".githooks/pre-commit" in text.replace("\\", "/")

    hooks_path = git(repo, "config", "--get", "core.hooksPath").stdout.strip()
    assert hooks_path == ".git/dfs-hooks"

    exclude = (repo / ".git" / "info" / "exclude").read_text(encoding="utf-8")
    assert ".dfs/" in exclude and ".worktrees/" in exclude
    attributes = (repo / ".git" / "info" / "attributes").read_text(encoding="utf-8")
    assert ".githooks/** text eol=lf" in attributes


def test_install_chains_an_adopted_upstream_and_forwards_other_hooks(
    tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = init_git_repo(tmp_path / "adopted")
    hooks = repo / ".githooks"
    hooks.mkdir()
    adopted = hooks / "pre-commit.adopted"
    adopted.write_bytes(b"#!/usr/bin/env sh\nexit 0\n")
    (hooks / "pre-push").write_bytes(b"#!/usr/bin/env sh\nexit 0\n")
    # A dead scaffold must never be chained, even if it is the only pre-commit in sight.
    (hooks / "pre-commit").write_bytes(b"#!/usr/bin/env sh\n# repo-hook-version: 8\nexit 0\n")

    rc, out, err = _install(repo, capsys)
    assert rc == 0, err
    body = _hook(repo).read_text(encoding="utf-8")
    assert "pre-commit.adopted" in body.replace("\\", "/")
    assert "repo-hook-version" not in body.split("UPSTREAM_HOOK=")[0].split("UPSTREAM_HOOK=")[-1]
    assert "forwarding .githooks/pre-push" in out

    forwarder = repo / ".git" / "dfs-hooks" / "pre-push"
    assert forwarder.is_file()
    assert "pre-push" in forwarder.read_text(encoding="utf-8").replace("\\", "/")


def test_install_skips_a_dead_scaffold_upstream(tmp_path: pathlib.Path) -> None:
    repo = init_git_repo(tmp_path / "scaffold_only")
    hooks = repo / ".githooks"
    hooks.mkdir()
    (hooks / "pre-commit").write_bytes(b"#!/usr/bin/env sh\n# repo-gate-version: 3\nexit 0\n")

    from dfs_cli.common import gitops
    from dfs_cli.install import _detect_upstream

    assert _detect_upstream(repo, gitops.git_dir(repo) or repo) is None


def test_install_vendors_no_scripts_into_the_repository(
    tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = init_git_repo(tmp_path / "no_vendor")
    assert _install(repo, capsys)[0] == 0
    assert not (repo / "scripts").exists()
    assert git(repo, "status", "--porcelain").stdout.strip() == ""


def test_install_print_only_emits_the_stop_snippet(
    tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = init_git_repo(tmp_path / "print_only")
    rc, out, err = _install(repo, capsys, "--print")
    assert rc == 0, err
    payload = json.loads(out)
    commands = [hook["command"] for entry in payload["hooks"]["Stop"] for hook in entry["hooks"]]
    assert commands == ["dfs-cli check --mode stop --claude-hook"]
    assert not _hook(repo).exists()


def test_install_writes_a_claude_stop_hook_idempotently(
    tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = init_git_repo(tmp_path / "agent")
    assert _install(repo, capsys, "--agent", "claude")[0] == 0

    settings = repo / ".claude" / "settings.json"
    payload = json.loads(settings.read_text(encoding="utf-8"))
    stop_entries = payload["hooks"]["Stop"]
    assert len(stop_entries) == 1
    assert stop_entries[0]["hooks"][0]["command"] == "dfs-cli check --mode stop --claude-hook"

    assert _install(repo, capsys, "--agent", "claude")[0] == 0
    assert len(json.loads(settings.read_text(encoding="utf-8"))["hooks"]["Stop"]) == 1


def test_install_preserves_existing_settings_and_rejects_broken_json(
    tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = init_git_repo(tmp_path / "settings")
    settings = repo / ".claude" / "settings.json"
    settings.parent.mkdir()
    settings.write_text(json.dumps({"model": "opus"}), encoding="utf-8")

    assert _install(repo, capsys, "--agent", "claude")[0] == 0
    payload = json.loads(settings.read_text(encoding="utf-8"))
    assert payload["model"] == "opus"
    assert payload["hooks"]["Stop"]

    settings.write_text("{not json", encoding="utf-8")
    rc, _, err = _install(repo, capsys, "--agent", "claude")
    assert rc == 1
    assert "not valid JSON" in err


def test_install_dry_run_writes_nothing(tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]) -> None:
    repo = init_git_repo(tmp_path / "dry")
    rc, out, err = _install(repo, capsys, "--dry-run")
    assert rc == 0, err
    assert "[DRY]" in out
    assert not _hook(repo).exists()
    assert git(repo, "config", "--get", "core.hooksPath").returncode != 0


def test_install_outside_git_blocks(tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]) -> None:
    plain = tmp_path / "plain"
    plain.mkdir()
    rc, _, err = _install(plain, capsys)
    assert rc == 1
    assert "not a Git repository" in err
    assert "[NEXT]" in err

def test_install_migrates_only_the_legacy_dfs_stop_command(
    tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = init_git_repo(tmp_path / "legacy")
    settings = repo / ".claude" / "settings.json"
    settings.parent.mkdir()
    custom = {"type": "command", "command": "echo dfs-cli check --mode stop"}
    group = {
        "matcher": "",
        "hooks": [
            custom,
            {"type": "command", "command": "dfs-cli check --mode stop", "timeout": 9},
        ],
    }
    settings.write_text(json.dumps({"model": "opus", "hooks": {"Stop": [group]}}), encoding="utf-8")
    before = settings.read_bytes()

    assert _install(repo, capsys, "--agent", "claude", "--dry-run")[0] == 0
    assert settings.read_bytes() == before

    assert _install(repo, capsys, "--agent", "claude")[0] == 0
    updated = json.loads(settings.read_bytes())
    assert updated["model"] == "opus"
    assert updated["hooks"]["Stop"] == [{
        "matcher": "",
        "hooks": [
            custom,
            {"type": "command", "command": "dfs-cli check --mode stop --claude-hook", "timeout": 9},
        ],
    }]
    first_install = settings.read_bytes()
    assert _install(repo, capsys, "--agent", "claude")[0] == 0
    assert settings.read_bytes() == first_install


def test_install_pi_wires_only_project_extension_and_ignores_it_locally(
    tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = init_git_repo(tmp_path / "pi")
    extensions = repo / ".pi" / "extensions"
    extensions.mkdir(parents=True)
    custom = extensions / "custom.ts"
    custom.write_text("// custom extension\n", encoding="utf-8")
    target = extensions / "dfs-cli.ts"

    rc, out, err = _install(repo, capsys, "--agent", "pi", "--dry-run")
    assert rc == 0, err
    assert "would write Pi extension" in out
    assert not target.exists() and not _hook(repo).exists()
    assert git(repo, "check-ignore", ".pi/extensions/dfs-cli.ts").returncode != 0

    assert _install(repo, capsys, "--agent", "pi")[0] == 0
    body = target.read_bytes()
    assert b"agent_before_settle" in body and b"\r\n" not in body
    assert b"MAX_RETRIES = 3" in body and b"let retried = false" not in body
    assert _hook(repo).exists() and not (repo / ".claude").exists()
    assert git(repo, "check-ignore", ".pi/extensions/dfs-cli.ts").returncode == 0
    assert git(repo, "check-ignore", ".pi/extensions/custom.ts").returncode != 0

    rc, out, err = _install(repo, capsys, "--agent", "pi")
    assert rc == 0, err
    assert "already wired" in out
    assert target.read_bytes() == body
    assert custom.read_text(encoding="utf-8") == "// custom extension\n"


def test_install_pi_print_only_and_refuses_unmanaged_file(
    tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = init_git_repo(tmp_path / "pi_custom")
    target = repo / ".pi" / "extensions" / "dfs-cli.ts"
    rc, out, err = _install(repo, capsys, "--agent", "pi", "--print")
    assert rc == 0, err
    assert out.startswith("// Managed by dfs-cli: Pi stop adapter")
    assert not target.exists() and not _hook(repo).exists()

    target.parent.mkdir(parents=True)
    target.write_text("// my extension", encoding="utf-8")
    rc, _, err = _install(repo, capsys, "--agent", "pi")
    assert rc == 1 and "will not overwrite" in err
    assert target.read_text(encoding="utf-8") == "// my extension"
    assert not _hook(repo).exists()
