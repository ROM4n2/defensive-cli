"""Hook proxy installation (`overlay`) and neutral tracked hook installation (`owned`)."""
from __future__ import annotations

import importlib.resources as pkg_resources
import json
import os
import pathlib
import shutil
import sys

from ..common import gitops
from ..common.fsio import atomic_replace, keep_backup, write_bytes
from ..common.report import say
from .constants import (
    ADOPTED_SUFFIX,
    HOOKS_PATH_BACKUP_KEY,
    LEGACY_ADOPTED_SUFFIXES,
    OVERLAY_HOOK_DIR,
    OWNED_HOOK_VERSION,
    OWNED_HOOK_VERSION_MARKER,
    UPSTREAM_HOOKS_REL,
)

STANDARD_UPSTREAM_DIRS = (".githooks", ".husky", ".git/hooks")


def adopted_path(hook: pathlib.Path) -> pathlib.Path:
    """Canonical adopted sibling for `hook` (for example `.githooks/pre-commit.adopted`)."""
    return hook.with_name(hook.name + ADOPTED_SUFFIX)


def adopted_orphans(hook: pathlib.Path) -> list[pathlib.Path]:
    """Legacy-suffix adopted siblings that no fail-closed wrapper will chain."""
    return [
        hook.with_name(hook.name + suffix)
        for suffix in LEGACY_ADOPTED_SUFFIXES
        if hook.with_name(hook.name + suffix).exists()
    ]


def rel_to_target(target: pathlib.Path, path: pathlib.Path) -> str:
    try:
        return path.resolve().relative_to(target.resolve()).as_posix()
    except ValueError:
        return path.as_posix()


def is_executable(target: pathlib.Path, path: pathlib.Path) -> bool:
    """Shared executability policy: a tracked file must be index mode 100755."""
    mode = gitops.index_mode(target, rel_to_target(target, path))
    if mode is not None:
        return mode == "100755"
    return os.access(path, os.X_OK)


def ensure_executable(target: pathlib.Path, hook: pathlib.Path) -> str | None:
    """Set filesystem `+x` where supported and force index mode 100755 when tracked."""
    try:
        os.chmod(hook, 0o755)
    except OSError:
        pass
    rel = rel_to_target(target, hook)
    return gitops.record_exec_bit(target, rel) if gitops.is_tracked(target, rel) else None


def version_key(value: str) -> tuple[int, ...] | None:
    parts = value.split(".")
    if not all(part.isdigit() for part in parts):
        return None
    return tuple(int(part) for part in parts)


def read_marker(path: pathlib.Path, marker: str) -> str | None:
    if not path.is_file():
        return None
    for line in path.read_text(encoding="utf-8", errors="replace").splitlines():
        if line.startswith(marker):
            return line.split(marker, 1)[1].strip()
    return None


def resolve_dfs_cli_bin() -> str:
    """Resolve `dfs-cli` binary to a forward-slash POSIX path safe for Windows Git sh."""
    found = shutil.which("dfs-cli")
    if found:
        return pathlib.Path(found).resolve().as_posix()
    argv0 = pathlib.Path(sys.argv[0])
    if argv0.name.lower().startswith("dfs-cli") and argv0.is_file():
        return argv0.resolve().as_posix()
    return "dfs-cli"


def _load_hook_template(name: str) -> bytes:
    ref = pkg_resources.files("dfs_cli.data.hooks").joinpath(name)
    return ref.read_bytes().replace(b"\r\n", b"\n")


def detect_upstream_hooks(target: pathlib.Path) -> dict[str, str | None]:
    """Detect existing upstream pre-commit / pre-push hooks without mutating them."""
    overlay_posix = OVERLAY_HOOK_DIR.as_posix()
    current_hp = gitops.hooks_path(target)
    candidate_dirs: list[pathlib.Path] = []

    if current_hp and current_hp.replace("\\", "/") != overlay_posix:
        p = pathlib.Path(current_hp)
        candidate_dirs.append(p if p.is_absolute() else (target / p))
    for rel in STANDARD_UPSTREAM_DIRS:
        candidate_dirs.append(target / rel)

    found: dict[str, str | None] = {"pre-commit": None, "pre-push": None, "previous_hooks_path": current_hp}
    for hook_name in ("pre-commit", "pre-push"):
        for d in candidate_dirs:
            cand = d / hook_name
            if cand.is_file():
                found[hook_name] = cand.resolve().as_posix()
                break
    return found


def install_overlay_hooks(target: pathlib.Path, *, dry_run: bool, take_hooks_path: bool) -> None:
    """Install `.git/dfs-hooks/{pre-commit,pre-push}` proxies wrapping detected upstream hooks."""
    detected = detect_upstream_hooks(target)
    prev_hp = detected.get("previous_hooks_path")
    overlay_posix = OVERLAY_HOOK_DIR.as_posix()

    if prev_hp and prev_hp.replace("\\", "/") not in (*STANDARD_UPSTREAM_DIRS, overlay_posix) and not take_hooks_path:
        say("WARN", f"core.hooksPath points at custom directory '{prev_hp}'; recording it in {UPSTREAM_HOOKS_REL.as_posix()} and chaining to it")

    upstream_file = target / UPSTREAM_HOOKS_REL
    if not dry_run:
        atomic_replace(upstream_file, (json.dumps(detected, indent=2) + "\n").encode("utf-8"))
        say("OK", f"recorded upstream hook discovery in {UPSTREAM_HOOKS_REL.as_posix()}")
    else:
        say("DRY", f"would record upstream hooks in {UPSTREAM_HOOKS_REL.as_posix()}")

    cli_bin = resolve_dfs_cli_bin()
    pairs = (
        ("pre-commit-proxy.sh", "pre-commit"),
        ("pre-push-proxy.sh", "pre-push"),
    )
    for tpl_name, hook_name in pairs:
        raw = _load_hook_template(tpl_name).decode("utf-8")
        upstream = detected.get(hook_name) or ""
        rendered = raw.replace("__DFS_CLI_BIN__", cli_bin).replace("__UPSTREAM_HOOK__", upstream)
        dest = target / OVERLAY_HOOK_DIR / hook_name
        wrote = write_bytes(dest, rendered.encode("utf-8"), dry_run, planned=f"would write {OVERLAY_HOOK_DIR.as_posix()}/{hook_name}")
        if wrote:
            try:
                os.chmod(dest, 0o755)
            except OSError:
                pass
            say("OK", f"installed {OVERLAY_HOOK_DIR.as_posix()}/{hook_name} (upstream={upstream or 'none'})")

    if prev_hp == overlay_posix:
        say("OK", f"core.hooksPath already {overlay_posix}")
    elif not dry_run:
        gitops.set_hooks_path(target, overlay_posix, backup_key=HOOKS_PATH_BACKUP_KEY, previous=prev_hp)
        say("GIT", f"core.hooksPath: {prev_hp or '(unset)'} -> {overlay_posix}")
    else:
        say("DRY", f"would set core.hooksPath = {overlay_posix}")


def install_owned_hook(
    target: pathlib.Path,
    *,
    dry_run: bool,
    force: bool,
    adopt: bool,
    take_hooks_path: bool,
) -> None:
    """Install 100% tool-neutral tracked `.githooks/pre-commit`."""
    body = _load_hook_template("owned-pre-commit.sh")
    hook = target / ".githooks" / "pre-commit"
    wrote = False

    if hook.exists() and force:
        if not dry_run:
            keep_backup(hook)
        wrote = write_bytes(hook, body, dry_run, planned="would force-install .githooks/pre-commit")
        if wrote:
            ensure_executable(target, hook)
            say("OK", "force-installed neutral .githooks/pre-commit (previous kept as pre-commit.bak)")
    elif not hook.exists():
        wrote = write_bytes(hook, body, dry_run, planned="would install .githooks/pre-commit")
        if wrote:
            ensure_executable(target, hook)
            say("OK", "installed neutral .githooks/pre-commit (LF, 0755)")
    else:
        installed = read_marker(hook, OWNED_HOOK_VERSION_MARKER)
        if installed is None:
            if adopt:
                adopted = adopted_path(hook)
                for legacy in adopted_orphans(hook):
                    say("WARN", f"legacy adopted hook '{legacy.name}' found; expected '{adopted.name}' (repo doctor fails until renamed)")
                if dry_run:
                    say("DRY", f"would adopt .githooks/pre-commit -> {adopted.name}")
                else:
                    if adopted.exists():
                        keep_backup(adopted)
                    shutil.copy2(hook, adopted)
                    wrote = write_bytes(hook, body, False)
                    ensure_executable(target, adopted)
                    ensure_executable(target, hook)
                    say("OK", f"adopted .githooks/pre-commit (original chained at {adopted.name})")
            else:
                say("OK", "existing .githooks/pre-commit preserved (project-owned; use --adopt to chain)")
        else:
            cur_k, want_k = version_key(installed), version_key(OWNED_HOOK_VERSION)
            if cur_k is not None and want_k is not None and cur_k < want_k:
                if not dry_run:
                    keep_backup(hook)
                wrote = write_bytes(hook, body, dry_run, planned=f"would upgrade .githooks/pre-commit v{installed} -> v{OWNED_HOOK_VERSION}")
                if wrote:
                    ensure_executable(target, hook)
                    say("OK", f"upgraded .githooks/pre-commit v{installed} -> v{OWNED_HOOK_VERSION}")
            else:
                say("OK", f"existing .githooks/pre-commit already at v{installed}")

    current = gitops.hooks_path(target)
    wanted = ".githooks"
    if current == wanted:
        say("OK", f"core.hooksPath already {wanted}")
    elif current is None or current in STANDARD_UPSTREAM_DIRS or take_hooks_path:
        if dry_run:
            say("DRY", f"would set core.hooksPath = {wanted}")
        else:
            gitops.set_hooks_path(target, wanted, backup_key=HOOKS_PATH_BACKUP_KEY, previous=current)
            say("GIT", f"core.hooksPath: {current or '(unset)'} -> {wanted}")
    else:
        say("WARN", f"core.hooksPath points at {current}; pass --take-hooks-path to switch to {wanted}")

    if not dry_run and hook.is_file():
        mode = gitops.index_mode(target, ".githooks/pre-commit")
        if mode and mode != "100755":
            new_mode = ensure_executable(target, hook)
            say("GIT", f".githooks/pre-commit index mode {mode} -> {new_mode}")
