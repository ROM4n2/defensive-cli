"""Shared Git inspection and configuration helpers."""
from __future__ import annotations

import pathlib
import subprocess


def run_git(target: pathlib.Path, *args: str, input_text: str | None = None) -> subprocess.CompletedProcess[str]:
    """Run git in `target` using UTF-8 decoding with replacement."""
    return subprocess.run(
        ["git", "-C", str(target), *args],
        input=input_text,
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
        check=False,
    )


def run_git_bytes(target: pathlib.Path, *args: str) -> subprocess.CompletedProcess[bytes]:
    return subprocess.run(
        ["git", "-C", str(target), *args],
        capture_output=True,
        check=False,
    )


def toplevel(target: pathlib.Path) -> pathlib.Path | None:
    """Return resolved Git repository root containing `target`, or None."""
    proc = run_git(target, "rev-parse", "--show-toplevel")
    if proc.returncode != 0 or not proc.stdout.strip():
        return None
    try:
        return pathlib.Path(proc.stdout.strip()).resolve()
    except OSError:
        return None


def git_dir(target: pathlib.Path) -> pathlib.Path | None:
    """Return resolved absolute git directory for `target`, or None."""
    proc = run_git(target, "rev-parse", "--path-format=absolute", "--git-dir")
    if proc.returncode != 0 or not proc.stdout.strip():
        # Older Git releases lack --path-format; --absolute-git-dir is the stable fallback.
        proc = run_git(target, "rev-parse", "--absolute-git-dir")
    if proc.returncode != 0 or not proc.stdout.strip():
        return None
    try:
        return pathlib.Path(proc.stdout.strip()).resolve()
    except OSError:
        return None


def current_branch(target: pathlib.Path) -> str | None:
    """Return current branch name, or None on detached HEAD / non-repo."""
    proc = run_git(target, "branch", "--show-current")
    if proc.returncode != 0:
        return None
    return proc.stdout.strip() or None


DETACHED_LABEL = "DETACHED"
_DETACHED_ALIASES = frozenset({"DETACHED", "HEAD", "(DETACHED)"})


def branch_label(target: pathlib.Path) -> str:
    """Return the current branch name, or `DETACHED` on a detached HEAD / non-repo."""
    return current_branch(target) or DETACHED_LABEL


def is_detached_label(value: str | None) -> bool:
    """True when `value` is one of the accepted detached-HEAD spellings."""
    return str(value or "").strip().upper() in _DETACHED_ALIASES


def branch_labels_match(left: str | None, right: str | None) -> bool:
    """Compare branch labels, treating detached-HEAD synonyms as equal."""
    if str(left or "").strip() == str(right or "").strip():
        return True
    return is_detached_label(left) and is_detached_label(right)


def head_sha(target: pathlib.Path) -> str | None:
    """Return full 40-char HEAD commit SHA, or None if repo has no commits."""
    proc = run_git(target, "rev-parse", "HEAD")
    if proc.returncode != 0:
        return None
    val = proc.stdout.strip()
    return val if len(val) >= 7 else None


def is_tracked(target: pathlib.Path, rel: str) -> bool:
    """True when `rel` is tracked in the Git index."""
    return run_git(target, "ls-files", "--error-unmatch", "--", rel).returncode == 0


def is_ignored(target: pathlib.Path, rel: str) -> bool:
    """True when Git ignores `rel` via `.gitignore`, `.git/info/exclude`, or global excludes."""
    return run_git(target, "check-ignore", "-q", "--", rel).returncode == 0


def hooks_path(target: pathlib.Path) -> str | None:
    """Return configured `core.hooksPath`, or None if unset."""
    proc = run_git(target, "config", "--get", "core.hooksPath")
    val = proc.stdout.strip()
    return val or None


def set_hooks_path(target: pathlib.Path, value: str, *, backup_key: str, previous: str | None) -> bool:
    """Set local `core.hooksPath` and record previous value if any."""
    if previous:
        run_git(target, "config", "--local", backup_key, previous)
    else:
        run_git(target, "config", "--local", "--unset", backup_key)
    return run_git(target, "config", "--local", "core.hooksPath", value).returncode == 0


def index_mode(target: pathlib.Path, rel: str) -> str | None:
    """Return Git index mode (`100755`/`100644`) for `rel`, or None if untracked."""
    proc = run_git(target, "ls-files", "-s", "--", rel)
    lines = proc.stdout.strip().splitlines()
    if not lines:
        return None
    return lines[0].split(maxsplit=1)[0]


def record_exec_bit(target: pathlib.Path, rel: str) -> str | None:
    """Ensure executable bit `100755` is stored in the Git index on Windows."""
    if index_mode(target, rel) is None:
        return None
    run_git(target, "update-index", "--chmod=+x", "--", rel)
    return index_mode(target, rel)


def cleanliness(target: pathlib.Path) -> tuple[str, str, str]:
    """Return `(status --porcelain, diff, diff --cached --name-only)`."""
    return (
        run_git(target, "status", "--porcelain").stdout.strip(),
        run_git(target, "diff").stdout.strip(),
        run_git(target, "diff", "--cached", "--name-only").stdout.strip(),
    )


def dirty_files(target: pathlib.Path, *, ignore_prefixes: tuple[str, ...] = (".dfs/",)) -> tuple[list[str] | None, str | None]:
    """Return normalized dirty/untracked paths excluding private runtime prefixes."""
    proc = run_git(target, "status", "--porcelain", "-uall")
    if proc.returncode != 0:
        return None, (proc.stderr or proc.stdout or "git status failed").strip()
    result: list[str] = []
    for raw in proc.stdout.splitlines():
        if len(raw) < 4:
            continue
        rel = raw[3:].strip()
        if " -> " in rel:
            rel = rel.split(" -> ", 1)[1].strip()
        rel = rel.strip('"').replace("\\", "/")
        while rel.startswith("./"):
            rel = rel[2:]
        if not rel:
            continue
        if any(rel == p.rstrip("/") or rel.startswith(p) for p in ignore_prefixes):
            continue
        result.append(rel)
    return result, None
