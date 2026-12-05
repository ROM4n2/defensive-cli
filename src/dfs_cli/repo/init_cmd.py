"""`dfs-cli repo init`, `emit-ci`, and `emit-checks` implementations."""
from __future__ import annotations

import argparse
import importlib.resources as pkg_resources
import pathlib
import sys

from ..common import gitops
from ..common.fsio import append_text, keep_backup, write_text
from ..common.report import say
from .constants import (
    EXCLUDE_PRIVATE_HEADER,
    GATE_VERSION,
    GATE_VERSION_MARKER,
    GITATTRIBUTES_HEADER,
    GITATTRIBUTES_LINES,
    IGNORE_HEADER,
    NEUTRAL_AGENTS_BODY,
    OVERLAY_MODE,
    OWNED_MODE,
    POINTER_BODY,
    POINTER_FILE,
    PRIVATE_ZONE_EXCLUDES,
    RULES_SSOT_FILE,
    SECRET_IGNORES,
)
from .hooks import install_overlay_hooks, install_owned_hook, read_marker, version_key


def _ensure_lines(path: pathlib.Path, wanted: list[str], header: str, *, dry_run: bool, noun: str) -> None:
    existing = path.read_text(encoding="utf-8", errors="replace").splitlines() if path.exists() else []
    missing = [line for line in wanted if line not in existing]
    if not missing:
        say("OK", f"{path.name} already carries all {len(wanted)} {noun}(s)")
        return
    prefix = "" if not existing else "\n"
    body = f"{prefix}{header}\n" + "\n".join(missing) + "\n"
    if append_text(path, body, dry_run, planned=f"would append {len(missing)} {noun}(s) to {path.name}"):
        say("OK", f"added {len(missing)} {noun}(s) to {path.name}")


def _install_owned_gates(target: pathlib.Path, *, dry_run: bool) -> None:
    """Install standalone, zero-branding stdlib hygiene & structure gates into `scripts/`."""
    gates_pkg = pkg_resources.files("dfs_cli.data.gates")
    wanted_k = version_key(GATE_VERSION)
    for fname in ("check_repo_hygiene.py", "check_repo_structure.py"):
        dest = target / "scripts" / fname
        rel = f"scripts/{fname}"
        body = gates_pkg.joinpath(fname).read_text(encoding="utf-8").replace("\r\n", "\n")
        damaged = dest.is_file() and dest.stat().st_size == 0
        installed = None if damaged else read_marker(dest, GATE_VERSION_MARKER)
        if dest.exists() and not damaged and installed is None:
            say("OK", f"{rel} present (project-owned) — preserved")
            continue
        cur_k = version_key(installed) if installed else None
        if cur_k is not None and wanted_k is not None and cur_k >= wanted_k:
            say("OK", f"{rel} already at v{installed}")
            continue
        if dry_run:
            say("DRY", f"would install standalone {rel} v{GATE_VERSION}")
            continue
        if dest.exists():
            keep_backup(dest)
        write_text(dest, body, dry_run=False)
        say("OK", f"installed standalone {rel} v{GATE_VERSION}")


def _ensure_owned_neutral_anchors(target: pathlib.Path, *, dry_run: bool) -> None:
    """Write 100% tool-neutral `AGENTS.md` (if missing) and 2-line `CLAUDE.md` pointer."""
    agents = target / RULES_SSOT_FILE
    if not agents.exists():
        if write_text(agents, NEUTRAL_AGENTS_BODY, dry_run, planned="would create neutral AGENTS.md"):
            say("OK", "created neutral AGENTS.md")
    else:
        say("OK", "AGENTS.md present — preserved")

    pointer = target / POINTER_FILE
    existing = pointer.read_text(encoding="utf-8", errors="replace") if pointer.exists() else ""
    if existing == POINTER_BODY:
        say("OK", "CLAUDE.md is a 2-line @AGENTS.md pointer")
        return
    if existing and not dry_run:
        keep_backup(pointer)
    if write_text(pointer, POINTER_BODY, dry_run, planned="would write 2-line CLAUDE.md pointer"):
        say("OK", "wrote 2-line CLAUDE.md pointer to AGENTS.md")


def _ensure_git_repo(target: pathlib.Path, *, overlay: bool, dry_run: bool) -> int:
    if (target / ".git").exists():
        return 0
    if overlay:
        if dry_run:
            say("DRY", "overlay mode expects an existing git repository")
            return 0
        print("[ERROR] overlay mode requires an existing git repository.", file=sys.stderr)
        return 2
    if dry_run:
        say("DRY", f"would run: git -C {target} init")
        return 0
    proc = gitops.run_git(target, "init")
    if proc.returncode != 0:
        print(f"[ERROR] git init failed: {proc.stderr.strip()}", file=sys.stderr)
        return 2
    say("GIT", f"initialized git repository at {target}")
    return 0


def _init_overlay(target: pathlib.Path, gdir: pathlib.Path, args: argparse.Namespace) -> int:
    _ensure_lines(
        gdir / "info" / "exclude",
        [*PRIVATE_ZONE_EXCLUDES, *SECRET_IGNORES],
        EXCLUDE_PRIVATE_HEADER,
        dry_run=args.dry_run,
        noun="private exclude",
    )
    _ensure_lines(
        gdir / "info" / "attributes",
        GITATTRIBUTES_LINES,
        GITATTRIBUTES_HEADER,
        dry_run=args.dry_run,
        noun="local LF pin",
    )
    if not args.dry_run:
        (target / ".dfs").mkdir(parents=True, exist_ok=True)
    install_overlay_hooks(target, dry_run=args.dry_run, take_hooks_path=args.take_hooks_path)
    if not args.dry_run:
        status, diff, staged = gitops.cleanliness(target)
        if not status and not diff and not staged:
            say("OK", "upstream tree is clean (git status / diff / staged all empty)")
        else:
            say("WARN", "repository had pre-existing working-tree changes; overlay added zero tracked files")
    return 0


def _init_owned(target: pathlib.Path, gdir: pathlib.Path, args: argparse.Namespace) -> int:
    # Owned mode: Public Zone stays 100% tool-neutral; Private Zone stays in .git/info/exclude only.
    _ensure_lines(
        gdir / "info" / "exclude",
        PRIVATE_ZONE_EXCLUDES,
        EXCLUDE_PRIVATE_HEADER,
        dry_run=args.dry_run,
        noun="private exclude",
    )
    _ensure_lines(target / ".gitignore", SECRET_IGNORES, IGNORE_HEADER, dry_run=args.dry_run, noun="secret ignore")
    _ensure_lines(
        target / ".gitattributes", GITATTRIBUTES_LINES, GITATTRIBUTES_HEADER, dry_run=args.dry_run, noun="LF pin"
    )
    install_owned_hook(
        target,
        dry_run=args.dry_run,
        force=args.force_hook,
        adopt=args.adopt,
        take_hooks_path=args.take_hooks_path,
    )
    if not args.no_gates:
        _install_owned_gates(target, dry_run=args.dry_run)
    _ensure_owned_neutral_anchors(target, dry_run=args.dry_run)
    return 0


def cmd_repo_init(args: argparse.Namespace) -> int:
    raw_target = args.target if args.target != "." else (getattr(args, "global_cwd", None) or ".")
    target = pathlib.Path(raw_target).expanduser()
    if not target.is_dir():
        print(f"[ERROR] target is not a directory: {target}", file=sys.stderr)
        return 2
    target = target.resolve()

    top = gitops.toplevel(target)
    if top is not None and top != target:
        print(
            f"[ERROR] target {target} is a subdirectory of git repo {top}; run repo init at the repository root.",
            file=sys.stderr,
        )
        return 2

    if args.adopt and args.force_hook:
        print("[ERROR] --adopt and --force-hook are mutually exclusive.", file=sys.stderr)
        return 2

    mode = OWNED_MODE if args.mode in (OWNED_MODE, "owner") else OVERLAY_MODE
    overlay = mode == OVERLAY_MODE

    rc = _ensure_git_repo(target, overlay=overlay, dry_run=args.dry_run)
    if rc != 0:
        return rc

    print(f"DFS repo init -> {target} [mode={mode}{', dry-run' if args.dry_run else ''}]")
    gdir = gitops.git_dir(target) or (target / ".git")
    if overlay:
        return _init_overlay(target, gdir, args)
    return _init_owned(target, gdir, args)


def cmd_emit_ci(args: argparse.Namespace) -> int:
    ci_pkg = pkg_resources.files("dfs_cli.data.ci")
    for label, name in (("CI steps", "ci-steps-github.yml"), ("Guard test", "ci-wiring-guard-test.py.txt")):
        ref = ci_pkg.joinpath(name)
        if not ref.is_file():
            print(f"[ERROR] template missing: {name}", file=sys.stderr)
            return 2
        print(f"# ===== {label}: {name} =====")
        print(ref.read_text(encoding="utf-8").rstrip())
    return 0


def cmd_emit_checks(args: argparse.Namespace) -> int:
    ref = pkg_resources.files("dfs_cli.data.hooks").joinpath("repo-checks.sh")
    if not ref.is_file():
        print("[ERROR] repo-checks.sh template missing", file=sys.stderr)
        return 2
    print(ref.read_text(encoding="utf-8").rstrip())
    return 0
