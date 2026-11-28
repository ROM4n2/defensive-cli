"""Read-only repository governance & hook-chain doctor (`dfs-cli repo doctor`)."""
from __future__ import annotations

import argparse
import pathlib
import sys
import tempfile

from ..common import gitops
from ..common.report import say
from ..leak.patterns import Allowlist
from ..leak.staged import run_staged_check
from .constants import (
    GATE_VERSION,
    GATE_VERSION_MARKER,
    OVERLAY_HOOK_DIR,
    OVERLAY_HOOK_VERSION_MARKER,
    OVERLAY_MODE,
    OWNED_HOOK_VERSION_MARKER,
    OWNED_MODE,
)
from .hooks import read_marker, version_key


def _resolve_mode(target: pathlib.Path, mode: str) -> str:
    if mode in (OWNED_MODE, "owner"):
        return OWNED_MODE
    if mode == OVERLAY_MODE:
        return OVERLAY_MODE
    return OVERLAY_MODE if (target / OVERLAY_HOOK_DIR / "pre-commit").is_file() else OWNED_MODE


def _run_synthetic_secret_probe(mode: str, hook: pathlib.Path) -> tuple[bool, str]:
    """Verify secret blocking against a runtime-constructed synthetic key in a scratch repo."""
    secret = "sk-" + "0" * 32
    with tempfile.TemporaryDirectory() as tmp:
        scratch = pathlib.Path(tmp)
        gitops.run_git(scratch, "init", "-q")
        gitops.run_git(scratch, "config", "user.email", "probe@example.invalid")
        gitops.run_git(scratch, "config", "user.name", "probe")
        (scratch / "leak.txt").write_text(f"token = {secret}\n", encoding="utf-8")
        gitops.run_git(scratch, "add", "leak.txt")
        if mode == OVERLAY_MODE:
            rc = run_staged_check(scratch, Allowlist([], []))
            return (rc == 1, "dfs-cli leak-check --staged blocked synthetic secret" if rc == 1 else "leak-check let synthetic secret pass")
        dest = scratch / ".githooks" / "pre-commit"
        dest.parent.mkdir(parents=True, exist_ok=True)
        dest.write_bytes(hook.read_bytes())
        gitops.run_git(scratch, "config", "core.hooksPath", ".githooks")
        proc = gitops.run_git(scratch, "commit", "-m", "probe")
        out = (proc.stdout or "") + (proc.stderr or "")
        if proc.returncode != 0 and "leak.txt" in out:
            return True, "owned pre-commit hook blocked synthetic secret (named leak.txt)"
        return False, f"owned hook probe unexpected result (rc={proc.returncode})"


def cmd_repo_doctor(args: argparse.Namespace) -> int:
    raw_target = args.target if args.target != "." else (getattr(args, "global_cwd", None) or ".")
    target = pathlib.Path(raw_target).expanduser()
    if not target.is_dir():
        print(f"[ERROR] target is not a directory: {target}", file=sys.stderr)
        return 2
    target = target.resolve()
    if gitops.toplevel(target) is None:
        print(f"[ERROR] target is not a git repository: {target}", file=sys.stderr)
        return 2

    resolved = _resolve_mode(target, args.mode)
    hook = target / (OVERLAY_HOOK_DIR / "pre-commit" if resolved == OVERLAY_MODE else pathlib.Path(".githooks") / "pre-commit")
    print(f"DFS repo doctor -> {target} [mode={resolved}]")

    gaps = 0
    if not hook.is_file():
        say("GAP", f"hook missing: {hook.relative_to(target).as_posix()}")
        return 1

    marker = OVERLAY_HOOK_VERSION_MARKER if resolved == OVERLAY_MODE else OWNED_HOOK_VERSION_MARKER
    ver = read_marker(hook, marker)
    if ver:
        say("OK", f"hook marker present (v{ver})")
    else:
        say("INFO", "hook has no managed version marker (project-owned)")

    hp = gitops.hooks_path(target)
    expected_hp = OVERLAY_HOOK_DIR.as_posix() if resolved == OVERLAY_MODE else ".githooks"
    if hp == expected_hp:
        say("OK", f"core.hooksPath = {hp}")
    else:
        say("GAP", f"core.hooksPath = {hp or '(unset)'}; expected {expected_hp}")
        gaps += 1

    if resolved == OVERLAY_MODE:
        pre_push = target / OVERLAY_HOOK_DIR / "pre-push"
        if pre_push.is_file():
            say("OK", f"overlay pre-push proxy present: {OVERLAY_HOOK_DIR.as_posix()}/pre-push")
        else:
            say("GAP", f"overlay pre-push proxy missing: {OVERLAY_HOOK_DIR.as_posix()}/pre-push")
            gaps += 1
    else:
        wanted_k = version_key(GATE_VERSION)
        for fname in ("check_repo_hygiene.py", "check_repo_structure.py"):
            gpath = target / "scripts" / fname
            if not gpath.is_file():
                say("GAP", f"scripts/{fname} missing")
                gaps += 1
                continue
            gv = read_marker(gpath, GATE_VERSION_MARKER)
            gk = version_key(gv) if gv else None
            if gk is not None and wanted_k is not None and gk < wanted_k:
                say("GAP", f"scripts/{fname} v{gv} < v{GATE_VERSION}")
                gaps += 1
            else:
                say("OK", f"scripts/{fname} present ({f'v{gv}' if gv else 'project-owned'})")

    if args.verify:
        ok, detail = _run_synthetic_secret_probe(resolved, hook)
        say("OK" if ok else "GAP", f"verify probe: {detail}")
        if not ok:
            gaps += 1

    return 1 if gaps else 0
