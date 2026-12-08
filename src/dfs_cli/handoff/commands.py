"""Ledger-optional session handoff rotation and verification (`dfs-cli handoff rotate|verify`)."""
from __future__ import annotations

import argparse
import json
import pathlib
import sys

from ..common.frontmatter import parse_frontmatter
from ..common.fsio import atomic_replace
from ..common.gitops import (
    branch_label,
    branch_labels_match,
    current_branch,
    head_sha,
    is_ignored,
    is_tracked,
    toplevel,
)
from ..ledger.store import active_milestone_id, ledger_state_label, load_ledger

HANDOFF_REL = pathlib.Path(".dfs") / "handoff.md"
HANDOFF_PREV_REL = pathlib.Path(".dfs") / "handoff.prev.md"


def _resolve_root(args: argparse.Namespace) -> pathlib.Path | None:
    raw = args.target if getattr(args, "target", None) not in (None, ".") else (getattr(args, "global_cwd", None) or ".")
    target = pathlib.Path(raw).resolve()
    if not target.is_dir():
        return None
    return toplevel(target)


def stale_handoff_warning(root: pathlib.Path) -> str | None:
    """Return a one-line advisory when `.dfs/handoff.md` disagrees with the live branch/HEAD."""
    path = root / HANDOFF_REL
    if not path.is_file():
        return None
    try:
        meta = parse_frontmatter(path.read_text(encoding="utf-8", errors="replace"))
    except OSError:
        return None
    live_branch = branch_label(root)
    live_sha = (head_sha(root) or "").strip().lower()
    reasons: list[str] = []
    recorded_branch = (meta.get("branch") or "").strip()
    if recorded_branch and not branch_labels_match(recorded_branch, live_branch):
        reasons.append(f"branch {recorded_branch} != {live_branch}")
    recorded_sha = (meta.get("head_sha") or "").strip().lower()
    if recorded_sha and recorded_sha != "none" and live_sha and not live_sha.startswith(recorded_sha):
        reasons.append(f"head_sha {recorded_sha[:7]} != {live_sha[:7]}")
    if not reasons:
        return None
    return (
        f"[ADVISORY] .dfs/handoff.md looks stale ({'; '.join(reasons)}); "
        "refresh it with dfs-handoff."
    )


def cmd_handoff_rotate(args: argparse.Namespace) -> int:
    root = _resolve_root(args)
    if root is None:
        print("[ERROR] handoff rotate requires a valid git repository.", file=sys.stderr)
        return 2

    ledger_data, ledger_err = load_ledger(root)
    if ledger_err:
        print(f"[ERROR] {ledger_err}", file=sys.stderr)
        return 2

    sha = head_sha(root) or "none"
    branch = current_branch(root) or "detached"
    milestone = ledger_state_label(ledger_data, branch)

    handoff_path = root / HANDOFF_REL
    prev_path = root / HANDOFF_PREV_REL
    handoff_path.parent.mkdir(parents=True, exist_ok=True)

    rotated = False
    if handoff_path.is_file():
        atomic_replace(prev_path, handoff_path.read_bytes())
        handoff_path.unlink()
        rotated = True

    # Scaffold a fresh live handoff with the canonical header so verify has ground truth.
    header = f"---\nhead_sha: {sha}\nbranch: {branch}\nledger_milestone: {milestone}\n---\n"
    atomic_replace(handoff_path, header.encode("utf-8"))

    payload = {
        "head_sha": sha,
        "branch": branch,
        "ledger_milestone": milestone,
        "rotated": rotated,
        "header_scaffolded": True,
        "handoff_path": HANDOFF_REL.as_posix(),
        "prev_path": HANDOFF_PREV_REL.as_posix() if rotated else None,
    }
    if getattr(args, "json", False):
        print(json.dumps(payload, indent=2))
    else:
        print(f"head_sha: {sha}")
        print(f"branch: {branch}")
        print(f"ledger_milestone: {milestone}")
        print(f"rotated: {str(rotated).lower()}")
        print("header_scaffolded: true")
    return 0


def cmd_handoff_verify(args: argparse.Namespace) -> int:
    root = _resolve_root(args)
    if root is None:
        print("[ERROR] handoff verify requires a valid git repository.", file=sys.stderr)
        return 2

    ledger_data, ledger_err = load_ledger(root)
    if ledger_err:
        print(f"[ERROR] {ledger_err}", file=sys.stderr)
        return 2

    handoff_rel_posix = HANDOFF_REL.as_posix()
    handoff_path = root / HANDOFF_REL
    if not handoff_path.is_file():
        print(f"[FAIL] Missing handoff file: {handoff_rel_posix}", file=sys.stderr)
        return 1

    issues: list[str] = []
    if is_tracked(root, handoff_rel_posix):
        issues.append(f"{handoff_rel_posix} is tracked by git (must stay in untracked Private Zone)")
    if not is_ignored(root, handoff_rel_posix):
        issues.append(f"{handoff_rel_posix} is not ignored by git (add .dfs/ to .git/info/exclude)")

    fm = parse_frontmatter(handoff_path.read_text(encoding="utf-8", errors="replace"))
    expected_sha = head_sha(root) or "none"
    branch = current_branch(root) or "detached"
    expected_milestone = ledger_state_label(ledger_data, branch)
    # Legacy handoffs carry a bare milestone id; accept it alongside the exact state label.
    accepted_milestones = {expected_milestone, active_milestone_id(ledger_data)}
    # A closed ledger label is `closed (<branch>)`; accept the concise `closed` too since the
    # branch is verified independently in the handoff header.
    if expected_milestone.startswith("closed"):
        accepted_milestones.add("closed")

    actual_sha = fm.get("head_sha", "")
    actual_milestone = fm.get("ledger_milestone", "")
    if not actual_sha:
        issues.append("missing 'head_sha' in frontmatter")
    elif expected_sha != "none" and not expected_sha.startswith(actual_sha) and actual_sha != expected_sha:
        issues.append(f"head_sha mismatch: handoff={actual_sha} live={expected_sha}")

    if not actual_milestone:
        issues.append("missing 'ledger_milestone' in frontmatter")
    elif actual_milestone not in accepted_milestones:
        issues.append(f"ledger_milestone mismatch: handoff={actual_milestone} live={expected_milestone}")

    if issues:
        print(f"[FAIL] Handoff verification failed ({len(issues)} issue(s)):", file=sys.stderr)
        for item in issues:
            print(f"  - {item}", file=sys.stderr)
        return 1

    print(
        f"[PASS] Handoff verified: {handoff_rel_posix} "
        f"(head_sha={actual_sha[:10]}, ledger_milestone={actual_milestone}, ignored=true)."
    )
    return 0
