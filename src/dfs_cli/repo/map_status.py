"""Repo-map staleness checker (`dfs-cli repo map-status`)."""
from __future__ import annotations

import argparse
import pathlib
import re
import sys

from ..common.gitops import head_sha, run_git, toplevel

REPO_MAP_REL = pathlib.Path(".dfs") / "repo-map.md"


def _extract_generated_sha(text: str) -> str | None:
    m = re.match(r"^---\n(.*?)\n---(?:\n|$)", text.replace("\r\n", "\n"), re.S)
    if not m:
        return None
    for line in m.group(1).splitlines():
        if ":" not in line:
            continue
        k, v = line.split(":", 1)
        if k.strip() == "generated_at_sha":
            val = v.strip().strip('"').strip("'")
            return val or None
    return None


def cmd_repo_map_status(args: argparse.Namespace) -> int:
    raw_target = args.target if args.target != "." else (getattr(args, "global_cwd", None) or ".")
    target = pathlib.Path(raw_target).expanduser()
    if not target.is_dir():
        print(f"[ERROR] target directory not found: {target}", file=sys.stderr)
        return 2
    root = toplevel(target.resolve())
    if root is None:
        print(f"[ERROR] not a git repository: {target}", file=sys.stderr)
        return 2

    map_path = root / REPO_MAP_REL
    if not map_path.is_file():
        print(f"[STALE] {REPO_MAP_REL.as_posix()} does not exist; run onboarding to create it.", file=sys.stderr)
        return 1

    try:
        text = map_path.read_text(encoding="utf-8")
    except OSError as exc:
        print(f"[ERROR] cannot read {map_path}: {exc}", file=sys.stderr)
        return 2

    gen_sha = _extract_generated_sha(text)
    if not gen_sha:
        print(f"[STALE] {REPO_MAP_REL.as_posix()} is missing 'generated_at_sha' frontmatter.", file=sys.stderr)
        return 1

    cur_head = head_sha(root)
    if not cur_head:
        print("[ERROR] repository has no commits (HEAD unresolvable).", file=sys.stderr)
        return 2

    if run_git(root, "cat-file", "-e", f"{gen_sha}^{{commit}}").returncode != 0:
        print(f"[STALE] generated_at_sha '{gen_sha}' is not a valid commit in this repository.", file=sys.stderr)
        return 1

    proc = run_git(root, "rev-list", "--count", f"{gen_sha}..HEAD")
    if proc.returncode != 0:
        print(f"[ERROR] git rev-list failed: {proc.stderr.strip()}", file=sys.stderr)
        return 2

    dist = int(proc.stdout.strip() or "0")
    limit = int(args.max_stale_commits)
    if dist > limit:
        print(
            f"[STALE] {REPO_MAP_REL.as_posix()} is {dist} commit(s) behind HEAD "
            f"(limit={limit}, generated_at_sha={gen_sha[:10]}, head={cur_head[:10]}).",
            file=sys.stderr,
        )
        return 1

    print(
        f"[FRESH] {REPO_MAP_REL.as_posix()} is {dist} commit(s) behind HEAD "
        f"(limit={limit}, generated_at_sha={gen_sha[:10]})."
    )
    return 0
