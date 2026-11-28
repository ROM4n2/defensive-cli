"""Adapters forwarding `dfs-cli repo hygiene` and `dfs-cli repo structure` to the single shared core."""
from __future__ import annotations

import argparse
import pathlib

from ..data.gates import check_repo_hygiene, check_repo_structure


def _resolve_root(args: argparse.Namespace) -> pathlib.Path:
    raw = getattr(args, "root", None) or getattr(args, "global_cwd", None)
    return pathlib.Path(raw).resolve() if raw else pathlib.Path.cwd()


def cmd_repo_hygiene(args: argparse.Namespace) -> int:
    argv: list[str] = ["--root", str(_resolve_root(args))]
    if args.staged:
        argv.append("--staged")
    if args.all:
        argv.append("--all")
    if args.no_git:
        argv.append("--no-git")
    if args.emit_baseline:
        argv.append("--emit-baseline")
    if args.ratchet_guard:
        argv.append("--ratchet-guard")
    if args.json:
        argv.append("--json")
    if args.explain:
        argv.append("--explain")
    return int(check_repo_hygiene.main(argv))


def cmd_repo_structure(args: argparse.Namespace) -> int:
    argv: list[str] = ["--root", str(_resolve_root(args))]
    if args.staged:
        argv.append("--staged")
    if args.all:
        argv.append("--all")
    if args.emit_baseline:
        argv.append("--emit-baseline")
    if args.ratchet_guard:
        argv.append("--ratchet-guard")
    if args.json:
        argv.append("--json")
    if args.explain:
        argv.append("--explain")
    return int(check_repo_structure.main(argv))
