"""Tests for ledger-optional `dfs-cli handoff rotate` and `dfs-cli handoff verify`."""
from __future__ import annotations

import json
import pathlib

import pytest

from conftest import git, init_git_repo, run_cli_inproc


def _ms(m_id: str, passed: bool, status: str = "pending") -> dict:
    return {"id": m_id, "passes": passed, "status": "completed" if passed else status}


def _write_ledger(
    repo: pathlib.Path,
    milestones: list[dict],
    *,
    branch: str = "main",
    active: str | None = None,
    closed: bool = False,
) -> None:
    data = {
        "schema_version": "4.0.0",
        "branch": branch,
        "gate_cmd": None,
        "rework_limit": 2,
        "active_milestone_id": active,
        "created_at": "2026-01-01T00:00:00",
        "last_updated": "2026-01-01T00:00:00",
        "milestones": milestones,
    }
    if closed:
        data["status"] = "closed"
    path = repo / ".dfs" / "ledger.json"
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(json.dumps(data), encoding="utf-8", newline="\n")


def test_handoff_ledger_optional_rotate_and_verify(
    tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = init_git_repo(tmp_path / "handoff_no_ledger")
    # Ensure .dfs/ is excluded via overlay init
    assert run_cli_inproc(["repo", "init", "--target", str(repo)], capsys)[0] == 0

    sha = git(repo, "rev-parse", "HEAD").stdout.strip()
    # First rotate with no ledger and no prior handoff -> succeeds with ledger_milestone: none
    rc, out, _ = run_cli_inproc(["handoff", "rotate", "--target", str(repo), "--json"], capsys)
    assert rc == 0
    data = json.loads(out)
    assert data["head_sha"] == sha
    assert data["ledger_milestone"] == "none"
    assert data["rotated"] is False
    assert data["header_scaffolded"] is True

    # Write matching .dfs/handoff.md with ledger_milestone: none -> verify exits 0
    handoff = repo / ".dfs" / "handoff.md"
    handoff.write_text(
        f"---\nhead_sha: {sha}\nbranch: main\nledger_milestone: none\n---\n# Handoff 1\n",
        encoding="utf-8",
        newline="\n",
    )
    rc_v, out_v, err_v = run_cli_inproc(["handoff", "verify", "--target", str(repo)], capsys)
    assert rc_v == 0, err_v
    assert "ledger_milestone=none" in out_v

    # Second rotate rolls .dfs/handoff.md -> .dfs/handoff.prev.md
    rc2, out2, _ = run_cli_inproc(["handoff", "rotate", "--target", str(repo), "--json"], capsys)
    assert rc2 == 0
    data2 = json.loads(out2)
    assert data2["rotated"] is True
    assert data2["header_scaffolded"] is True
    # rotate scaffolds a fresh live handoff carrying the canonical header
    assert handoff.is_file()
    assert "ledger_milestone: none" in handoff.read_text(encoding="utf-8")
    assert "# Handoff 1" in (repo / ".dfs" / "handoff.prev.md").read_text(encoding="utf-8")


def test_handoff_with_active_ledger_and_mismatch_detection(
    tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = init_git_repo(tmp_path / "handoff_ledger")
    assert run_cli_inproc(["repo", "init", "--target", str(repo)], capsys)[0] == 0
    assert git(repo, "checkout", "-b", "feat/h").returncode == 0
    assert run_cli_inproc(["-C", str(repo), "ledger", "init", "--milestones", "M1,M2", "--branch", "feat/h"], capsys)[0] == 0
    assert run_cli_inproc(["-C", str(repo), "ledger", "start", "--milestone", "M1"], capsys)[0] == 0

    sha = git(repo, "rev-parse", "HEAD").stdout.strip()
    rc, out, _ = run_cli_inproc(["handoff", "rotate", "--target", str(repo)], capsys)
    assert rc == 0
    assert "ledger_milestone: M1" in out

    # Mismatched milestone -> verify fails exit 1
    handoff = repo / ".dfs" / "handoff.md"
    handoff.write_text(f"---\nhead_sha: {sha}\nledger_milestone: none\n---\n", encoding="utf-8")
    rc_bad, _, err_bad = run_cli_inproc(["handoff", "verify", "--target", str(repo)], capsys)
    assert rc_bad == 1 and "ledger_milestone mismatch" in err_bad

    # Matching milestone + sha -> verify passes exit 0
    handoff.write_text(f"---\nhead_sha: {sha}\nledger_milestone: M1\n---\n", encoding="utf-8")
    assert run_cli_inproc(["handoff", "verify", "--target", str(repo)], capsys)[0] == 0

    # If .dfs/ is NOT ignored by git -> verify fails exit 1
    (repo / ".git" / "info" / "exclude").write_text("", encoding="utf-8")
    rc_ign, _, err_ign = run_cli_inproc(["handoff", "verify", "--target", str(repo)], capsys)
    assert rc_ign == 1 and "not ignored by git" in err_ign


def test_handoff_rotate_reports_exact_ledger_state(
    tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = init_git_repo(tmp_path / "handoff_state")
    assert run_cli_inproc(["repo", "init", "--target", str(repo)], capsys)[0] == 0

    def label() -> str:
        rc, out, err = run_cli_inproc(["handoff", "rotate", "--target", str(repo), "--json"], capsys)
        assert rc == 0, err
        return json.loads(out)["ledger_milestone"]

    assert label() == "none"

    _write_ledger(repo, [_ms("M1", True)], branch="feat/state")
    assert label() == "off-branch (feat/state != main, 1/1)"

    assert git(repo, "checkout", "-b", "feat/state").returncode == 0
    assert label() == "completed (1/1, unclosed)"

    _write_ledger(repo, [_ms("M1", True), _ms("M2", False, "in_progress")], branch="feat/state", active="M2")
    assert label() == "M2 (1/2)"

    _write_ledger(
        repo, [_ms("M1", True), _ms("M2", False, "in_progress")], branch="feat/state", active="M2", closed=True
    )
    closed_label = label()
    assert closed_label == "closed (feat/state)"

    # The emitted state label must round-trip through handoff verify
    sha = git(repo, "rev-parse", "HEAD").stdout.strip()
    (repo / ".dfs" / "handoff.md").write_text(
        f"---\nhead_sha: {sha}\nbranch: feat/state\nledger_milestone: {closed_label}\n---\n# Handoff\n",
        encoding="utf-8",
        newline="\n",
    )
    rc_v, out_v, err_v = run_cli_inproc(["handoff", "verify", "--target", str(repo)], capsys)
    assert rc_v == 0, err_v
    assert "ledger_milestone=closed (feat/state)" in out_v


def test_handoff_rotate_scaffolds_live_header_and_verify_closed_variants(
    tmp_path: pathlib.Path, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = init_git_repo(tmp_path / "handoff_scaffold")
    assert run_cli_inproc(["repo", "init", "--target", str(repo)], capsys)[0] == 0
    assert git(repo, "checkout", "-b", "feat/scaf").returncode == 0

    # Active ledger: rotate must embed the live milestone directly into the handoff header.
    _write_ledger(repo, [_ms("M1", True), _ms("M2", False, "in_progress")], branch="feat/scaf", active="M2")
    rc, out, err = run_cli_inproc(["handoff", "rotate", "--target", str(repo)], capsys)
    assert rc == 0, err
    assert "rotated: false" in out
    assert "header_scaffolded: true" in out
    handoff = repo / ".dfs" / "handoff.md"
    assert handoff.is_file()
    text = handoff.read_text(encoding="utf-8")
    assert "ledger_milestone: M2 (1/2)" in text
    assert "branch: feat/scaf" in text
    # Freshly scaffolded header verifies cleanly (no manual authoring needed).
    assert run_cli_inproc(["handoff", "verify", "--target", str(repo)], capsys)[0] == 0

    # Closed ledger: verify accepts BOTH the exact `closed (<branch>)` and the concise `closed`.
    _write_ledger(repo, [_ms("M1", True), _ms("M2", True)], branch="feat/scaf", closed=True)
    sha = git(repo, "rev-parse", "HEAD").stdout.strip()
    for label in ("closed (feat/scaf)", "closed"):
        handoff.write_text(
            f"---\nhead_sha: {sha}\nbranch: feat/scaf\nledger_milestone: {label}\n---\n",
            encoding="utf-8",
            newline="\n",
        )
        rc_v, _, err_v = run_cli_inproc(["handoff", "verify", "--target", str(repo)], capsys)
        assert rc_v == 0, f"label={label!r} err={err_v}"

    # A mismatched active milestone must still fail with the clear handoff/live diagnostic.
    _write_ledger(repo, [_ms("M1", True), _ms("M2", False, "in_progress")], branch="feat/scaf", active="M2")
    handoff.write_text(
        f"---\nhead_sha: {sha}\nbranch: feat/scaf\nledger_milestone: M1\n---\n",
        encoding="utf-8",
        newline="\n",
    )
    rc_bad, _, err_bad = run_cli_inproc(["handoff", "verify", "--target", str(repo)], capsys)
    assert rc_bad == 1 and "ledger_milestone mismatch" in err_bad
    assert "handoff=M1" in err_bad and "live=M2 (1/2)" in err_bad
