"""Inspect a single file's bytes independently of Git discovery and reporting."""
from __future__ import annotations

import ast
import re
from pathlib import Path, PurePosixPath

DEFAULT_MAX_BYTES = 500 * 1024  # 500 KB (pre-commit-hooks standard)
DEFAULT_MAX_SOURCE_LINES = 1000  # pylint C0302 max-module-lines default
SOURCE_SUFFIXES = frozenset({".py", ".typ", ".sh", ".ts", ".tsx", ".js", ".jsx", ".go", ".rs"})

DEFAULT_CONTEXT_BUDGETS: dict[str, tuple[int, int]] = {
    "AGENTS.md": (80, 8 * 1024),
}

#: Per-module line budgets. Keys starting with ``_`` are documentation, not paths.
MODULE_BUDGETS_PATH = Path("data") / "module_budgets.json"

# Machine-local absolute paths. Deliberately narrow: it targets the well-known
# user/workspace roots, not every drive-letter string.
HOST_PATH_RE = re.compile(
    "(?:"
    r"(?<![A-Za-z0-9_])[A-Za-z]:(?:/|\\{1,2})(?:Users|Code|WorkSpace|Obsidian|Desktop|Documents"
    r"|Downloads|AppData|ProgramData|Program Files|Java|Android)(?:/|\\{1,2}|$)"
    "|"
    r"""(?:^|[\s"'`(])(?:/Users/[A-Za-z0-9._-]+/|/home/[A-Za-z0-9._-]+/|/[cde]/(?:Users|Code|WorkSpace)/)"""
    "|"
    r"file:///(?:[A-Za-z]:|Users/|home/)"
    ")"
)  # git:allow-abs-path

CONFLICT_RE = re.compile(r"^(?:<{7} |>{7} |={7}$)")

def _is_binary(data: bytes) -> bool:
    return b"\x00" in data[:8192]


def _size_limit(norm_rel: str, max_bytes: int, patterns: dict[str, int]) -> int:
    """Per-path size cap: a matching pattern can only raise the default, never lower it."""
    limit = max_bytes
    posix = PurePosixPath(norm_rel)
    for pattern, pattern_limit in patterns.items():
        if posix.match(pattern):
            limit = max(limit, pattern_limit)
    return limit


def _check_line_rules(norm_rel: str, lines: list[str]) -> list[str]:
    """Conflict markers and hardcoded host paths, line by line."""
    failures: list[str] = []
    for lineno, line in enumerate(lines, 1):
        if "git:allow-conflict-marker" not in line and CONFLICT_RE.match(line):
            failures.append(f"[CONFLICT] {norm_rel}:{lineno}: unresolved merge conflict marker")
        if "git:allow-abs-path" not in line and HOST_PATH_RE.search(line):
            failures.append(
                f"[ABS_PATH] {norm_rel}:{lineno}: hardcoded machine-local absolute path "
                "(use relative path or add 'git:allow-abs-path')"
            )
    return failures


def _context_budget_failure(
    norm_rel: str, nlines: int, size: int, budgets: dict[str, tuple[int, int]]
) -> str | None:
    if norm_rel not in budgets:
        return None
    max_lines, max_ctx_bytes = budgets[norm_rel]
    if nlines <= max_lines and size <= max_ctx_bytes:
        return None
    return (
        f"[BUDGET] {norm_rel}: {nlines} lines / {size} bytes exceeds "
        f"{max_lines} lines / {max_ctx_bytes} bytes context budget"
    )


def _module_budget_failure(
    norm_rel: str, nlines: int, module_budgets: dict[str, int] | None
) -> str | None:
    """A declared per-module budget is a contract: the `git:allow-bloat` pragma does not silence it."""
    if not module_budgets or norm_rel not in module_budgets:
        return None
    declared = module_budgets[norm_rel]
    if nlines <= declared:
        return None
    return (
        f"[MODULE_BUDGET] {norm_rel}: {nlines} lines exceeds the declared {declared}-line "
        f"architecture budget ({MODULE_BUDGETS_PATH.as_posix()})"
    )


def check_blob(
    rel: str,
    data: bytes,
    *,
    disk_path: Path | None = None,
    max_bytes: int = DEFAULT_MAX_BYTES,
    large_file_patterns: dict[str, int] | None = None,
    max_source_lines: int = DEFAULT_MAX_SOURCE_LINES,
    context_budgets: dict[str, tuple[int, int]] | None = None,
    module_budgets: dict[str, int] | None = None,
) -> list[str]:
    """Audit one tracked/staged file's bytes and return violation messages."""
    failures: list[str] = []
    norm_rel = rel.replace("\\", "/")
    patterns = large_file_patterns or {}
    budgets = context_budgets if context_budgets is not None else DEFAULT_CONTEXT_BUDGETS

    if disk_path is not None and disk_path.is_symlink() and not disk_path.exists():
        failures.append(f"[SYMLINK] {norm_rel}: broken symbolic link")

    binary = _is_binary(data)
    text = "" if binary else data.decode("utf-8", errors="replace")

    limit = _size_limit(norm_rel, max_bytes, patterns)
    if len(data) > limit and "git:allow-large-file" not in text:
        size_kb = (len(data) + 1023) // 1024
        failures.append(
            f"[LARGE] {norm_rel}: {size_kb} KB exceeds {limit // 1024} KB cap "
            "(split/ignore or add 'git:allow-large-file')"
        )

    if binary:
        return failures

    lines = text.splitlines()
    nlines = len(lines)
    suffix = Path(norm_rel).suffix.lower()

    if suffix in SOURCE_SUFFIXES and nlines > max_source_lines and "git:allow-bloat" not in text:
        failures.append(
            f"[BLOAT] {norm_rel}: {nlines} lines exceeds {max_source_lines}-line limit "
            "(split module or add 'git:allow-bloat')"
        )

    for failure in (
        _context_budget_failure(norm_rel, nlines, len(data), budgets),
        _module_budget_failure(norm_rel, nlines, module_budgets),
    ):
        if failure:
            failures.append(failure)

    failures.extend(_check_line_rules(norm_rel, lines))

    if suffix == ".py":
        try:
            ast.parse(text, filename=norm_rel)
        except SyntaxError as exc:
            failures.append(f"[SYNTAX] {norm_rel}:{exc.lineno}: {exc.msg}")

    return failures
