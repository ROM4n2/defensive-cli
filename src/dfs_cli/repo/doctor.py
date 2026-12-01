"""Read-only repository governance & hook-chain doctor (`dfs-cli repo doctor`)."""
from __future__ import annotations

import argparse
import contextlib
import io
import os
import pathlib
import sys
import tempfile

from ..common import gitops
from ..common.report import say
from ..leak.patterns import Allowlist
from ..leak.staged import run_staged_check
from .constants import (
    ADOPTED_SUFFIX,
    GATE_VERSION,
    GATE_VERSION_MARKER,
    LEGACY_ADOPTED_SUFFIXES,
    OVERLAY_HOOK_DIR,
    OVERLAY_HOOK_VERSION,
    OVERLAY_HOOK_VERSION_MARKER,
    OVERLAY_MODE,
    OWNED_HOOK_VERSION,
    OWNED_HOOK_VERSION_MARKER,
    OWNED_MODE,
)
from .hooks import adopted_path, is_executable, read_marker, rel_to_target, version_key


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
            buf = io.StringIO()
            with contextlib.redirect_stdout(buf), contextlib.redirect_stderr(buf):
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


def _scan_adopted_chain(target: pathlib.Path, hook: pathlib.Path) -> int:
    """Fail on legacy-suffix adopted siblings and on non-executable canonical adopted hooks."""
    gaps = 0
    hooks_dir = hook.parent
    if not hooks_dir.is_dir():
        return 0
    for path in sorted(hooks_dir.iterdir()):
        if not path.is_file():
            continue
        rel = rel_to_target(target, path)
        legacy_suffix = next((s for s in LEGACY_ADOPTED_SUFFIXES if path.name.endswith(s)), None)
        if legacy_suffix is not None:
            expected = path.name[: -len(legacy_suffix)] + ADOPTED_SUFFIX
            say("GAP", f"orphaned adopted hook '{rel}' uses legacy suffix; expected '{expected}'", err=True)
            gaps += 1
        elif path.name.endswith(ADOPTED_SUFFIX):
            if is_executable(target, path):
                say("OK", f"adopted hook '{rel}' present and executable (100755)")
            else:
                mode = gitops.index_mode(target, rel) or "filesystem bit missing"
                say("GAP", f"adopted hook '{rel}' is not executable ({mode}); run 'git update-index --chmod=+x {rel}'", err=True)
                gaps += 1
    return gaps


def _run_adopted_chain_probe(hook: pathlib.Path) -> tuple[bool, str]:
    """Prove the wrapper invokes the canonical adopted sibling using a scratch repo + marker."""
    adopted_name = hook.name + ADOPTED_SUFFIX
    with tempfile.TemporaryDirectory() as tmp:
        scratch = pathlib.Path(tmp)
        gitops.run_git(scratch, "init", "-q")
        gitops.run_git(scratch, "config", "user.email", "probe@example.invalid")
        gitops.run_git(scratch, "config", "user.name", "probe")
        hooks_dir = scratch / ".githooks"
        hooks_dir.mkdir(parents=True, exist_ok=True)
        wrapper = hooks_dir / hook.name
        wrapper.write_bytes(hook.read_bytes())
        adopted = hooks_dir / adopted_name
        adopted.write_bytes(
            b"#!/usr/bin/env sh\n"
            b"printf 'chain-ok\\n' > \"$(git rev-parse --show-toplevel)/adopted-chain-marker\"\n"
            b"exit 0\n"
        )
        for path in (wrapper, adopted):
            try:
                os.chmod(path, 0o755)
            except OSError:
                pass
        adopted_rel = f".githooks/{adopted_name}"
        gitops.run_git(scratch, "add", adopted_rel)
        gitops.run_git(scratch, "update-index", "--chmod=+x", "--", adopted_rel)
        (scratch / "probe.txt").write_text("adopted chain probe\n", encoding="utf-8")
        gitops.run_git(scratch, "add", "probe.txt")
        gitops.run_git(scratch, "config", "core.hooksPath", ".githooks")
        proc = gitops.run_git(scratch, "commit", "-m", "adopted-chain-probe")
        if proc.returncode == 0 and (scratch / "adopted-chain-marker").is_file():
            return True, "adopted hook executed through wrapper chain (marker written)"
        out = ((proc.stdout or "") + (proc.stderr or "")).strip().replace("\n", " ")[:200]
        return False, f"adopted hook not invoked through wrapper (rc={proc.returncode}): {out}"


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
        say("GAP", f"hook missing: {hook.relative_to(target).as_posix()}", err=True)
        return 1

    marker = OVERLAY_HOOK_VERSION_MARKER if resolved == OVERLAY_MODE else OWNED_HOOK_VERSION_MARKER
    wanted_version = OVERLAY_HOOK_VERSION if resolved == OVERLAY_MODE else OWNED_HOOK_VERSION
    ver = read_marker(hook, marker)
    if ver:
        cur_k, want_k = version_key(ver), version_key(wanted_version)
        if cur_k is not None and want_k is not None and cur_k < want_k:
            say("GAP", f"hook marker v{ver} < v{wanted_version} (outdated fail-open wrapper); re-run 'dfs-cli repo init'", err=True)
            gaps += 1
        else:
            say("OK", f"hook marker present (v{ver})")
    else:
        say("INFO", "hook has no managed version marker (project-owned)")

    hp = gitops.hooks_path(target)
    expected_hp = OVERLAY_HOOK_DIR.as_posix() if resolved == OVERLAY_MODE else ".githooks"
    if hp == expected_hp:
        say("OK", f"core.hooksPath = {hp}")
    else:
        say("GAP", f"core.hooksPath = {hp or '(unset)'}; expected {expected_hp}", err=True)
        gaps += 1

    if resolved == OVERLAY_MODE:
        pre_push = target / OVERLAY_HOOK_DIR / "pre-push"
        if pre_push.is_file():
            say("OK", f"overlay pre-push proxy present: {OVERLAY_HOOK_DIR.as_posix()}/pre-push")
        else:
            say("GAP", f"overlay pre-push proxy missing: {OVERLAY_HOOK_DIR.as_posix()}/pre-push", err=True)
            gaps += 1
    else:
        wanted_k = version_key(GATE_VERSION)
        for fname in ("check_repo_hygiene.py", "check_repo_structure.py"):
            gpath = target / "scripts" / fname
            if not gpath.is_file():
                say("GAP", f"scripts/{fname} missing", err=True)
                gaps += 1
                continue
            gv = read_marker(gpath, GATE_VERSION_MARKER)
            gk = version_key(gv) if gv else None
            if gk is not None and wanted_k is not None and gk < wanted_k:
                say("GAP", f"scripts/{fname} v{gv} < v{GATE_VERSION}", err=True)
                gaps += 1
            else:
                say("OK", f"scripts/{fname} present ({f'v{gv}' if gv else 'project-owned'})")

    gaps += _scan_adopted_chain(target, hook)

    if args.verify:
        ok, detail = _run_synthetic_secret_probe(resolved, hook)
        say("OK" if ok else "GAP", f"verify probe: {detail}", err=not ok)
        if not ok:
            gaps += 1
        adopted = adopted_path(hook)
        if adopted.is_file() and is_executable(target, adopted):
            ok_chain, detail_chain = _run_adopted_chain_probe(hook)
            say("OK" if ok_chain else "GAP", f"verify adopted chain probe: {detail_chain}", err=not ok_chain)
            if not ok_chain:
                gaps += 1

    return 1 if gaps else 0
