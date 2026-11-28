"""Standalone static defect and hardcoded host-path scanner (`dfs-cli repo scan`)."""
from __future__ import annotations

import argparse
import ast
import os
import pathlib
import re
import sys

DEFAULT_BANNED_PATH_RE = re.compile(
    r"(?:[A-Za-z]:/(?:Users|Obsidian|home|Code|Documents)/[A-Za-z0-9_.-]+|/(?:home|Users)/[A-Za-z0-9_.-]+)",
    re.IGNORECASE,
)


def _check_python_file(
    fp: pathlib.Path, content: str, banned_re: re.Pattern[str], *, check_defects: bool, fail_fast: bool
) -> list[str]:
    violations: list[str] = []
    try:
        tree = ast.parse(content, filename=str(fp))
    except SyntaxError:
        return [f"{fp}:1: [SYNTAX_ERROR] failed to parse python AST"]

    if check_defects:
        for node in ast.walk(tree):
            if isinstance(node, (ast.FunctionDef, ast.AsyncFunctionDef)) and node.name.startswith("test_"):
                body = [
                    s
                    for s in node.body
                    if not (isinstance(s, ast.Expr) and isinstance(s.value, ast.Constant) and isinstance(s.value.value, str))
                ]
                if len(body) == 0 or (
                    len(body) == 1
                    and (
                        isinstance(body[0], ast.Pass)
                        or (isinstance(body[0], ast.Expr) and isinstance(body[0].value, ast.Constant) and body[0].value.value is Ellipsis)
                    )
                ):
                    violations.append(f"{fp}:{node.lineno}: [VACUOUS_TEST] empty test body in '{node.name}'")
                    if fail_fast:
                        return violations

    for node in ast.walk(tree):
        if isinstance(node, ast.Constant) and isinstance(node.value, str):
            norm_val = node.value.replace("\\", "/")
            if banned_re.search(norm_val):
                violations.append(f"{fp}:{node.lineno}: [HARDCODED_PATH] found absolute path literal '{node.value}'")
                if fail_fast:
                    return violations
    return violations


def _check_markdown_file(
    fp: pathlib.Path, content: str, banned_re: re.Pattern[str], *, fail_fast: bool
) -> list[str]:
    violations: list[str] = []
    for idx, line in enumerate(content.splitlines(), 1):
        m = banned_re.search(line.replace("\\", "/"))
        if m:
            violations.append(f"{fp}:{idx}: [HARDCODED_PATH] found absolute path literal '{m.group(0)}'")
            if fail_fast:
                return violations
    return violations


def cmd_repo_scan(args: argparse.Namespace) -> int:
    target_dir = pathlib.Path(args.scan_dir)
    if not target_dir.is_absolute() and getattr(args, "global_cwd", None):
        target_dir = pathlib.Path(args.global_cwd) / target_dir
    if not target_dir.exists() or not target_dir.is_dir():
        print(f"ENVIRONMENT_ERROR: scan directory does not exist: {target_dir}", file=sys.stderr)
        return 2

    if args.banned_pattern:
        try:
            banned_re = re.compile(args.banned_pattern, re.IGNORECASE)
        except re.error as exc:
            print(f"ENVIRONMENT_ERROR: invalid regex pattern: {exc}", file=sys.stderr)
            return 2
    else:
        banned_re = DEFAULT_BANNED_PATH_RE

    scanned = 0
    violations: list[str] = []
    traversal_err = False

    def _on_err(err: OSError) -> None:
        nonlocal traversal_err
        traversal_err = True
        print(f"ENVIRONMENT_ERROR: traversal failed: {err}", file=sys.stderr)

    for dirpath, dirnames, filenames in os.walk(target_dir, onerror=_on_err):
        if traversal_err:
            return 2
        dirnames[:] = [d for d in dirnames if d not in {".git", "__pycache__", ".pytest_cache", ".venv", "node_modules"}]
        for fname in filenames:
            if not fname.endswith((".py", ".md")):
                continue
            fp = (pathlib.Path(dirpath) / fname).resolve()
            scanned += 1
            try:
                content = fp.read_text(encoding="utf-8", errors="replace")
            except OSError as exc:
                print(f"ENVIRONMENT_ERROR: failed to read {fp}: {exc}", file=sys.stderr)
                return 2
            if fname.endswith(".py"):
                found = _check_python_file(fp, content, banned_re, check_defects=args.check_defects, fail_fast=args.fail_fast)
            else:
                found = _check_markdown_file(fp, content, banned_re, fail_fast=args.fail_fast)
            violations.extend(found)
            if args.fail_fast and violations:
                violations = violations[:1]
                break
        if args.fail_fast and violations:
            break

    if scanned == 0:
        print("ENVIRONMENT_ERROR: zero targets scanned, empty target set", file=sys.stderr)
        return 2
    if violations:
        for v in violations:
            print(v, file=sys.stderr)
        return 1
    print(f"[PASS] repo scan verified {scanned} file(s).")
    return 0
