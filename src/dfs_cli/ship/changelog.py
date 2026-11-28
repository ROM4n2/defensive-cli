"""Conventional-commits changelog draft generator (`dfs-cli ship changelog`)."""
from __future__ import annotations

import argparse
from datetime import date
import pathlib
import re
import subprocess
import sys

from ..common.fsio import write_text

ENTRY_HEADING = re.compile(r"^#{2,3}\s+\S*?v?\d+\.\d+\.\d+")
SEMVER = re.compile(r"\d+\.\d+\.\d+")


def _run_git(cwd: pathlib.Path, cmd: list[str]) -> str:
    proc = subprocess.run(
        ["git", "-C", str(cwd), *cmd],
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
        encoding="utf-8",
        errors="replace",
        check=False,
    )
    if proc.returncode != 0 or proc.stdout is None:
        return ""
    return proc.stdout.strip()


def _commit_range(cwd: pathlib.Path) -> tuple[str, str]:
    latest = _run_git(cwd, ["describe", "--tags", "--abbrev=0"])
    if latest:
        return latest, f"{latest}..HEAD"
    first = _run_git(cwd, ["rev-list", "--max-parents=0", "HEAD"])
    return "Initial", f"{first}..HEAD" if first else "HEAD"


def parse_commits(cwd: pathlib.Path, commit_range: str) -> dict[str, list[str]]:
    raw = _run_git(cwd, ["log", commit_range, "--pretty=format:%h %s"])
    cats: dict[str, list[str]] = {"breaking": [], "features": [], "fixes": [], "perf": [], "others": []}
    for line in raw.splitlines():
        line = line.strip()
        if not line:
            continue
        parts = line.split(" ", 1)
        sha = parts[0]
        msg = parts[1] if len(parts) > 1 else ""
        if "BREAKING CHANGE:" in msg or "!:" in msg:
            cats["breaking"].append(f"- **{msg}** (`{sha}`)")
        elif msg.startswith("feat"):
            cats["features"].append(f"- {msg} (`{sha}`)")
        elif msg.startswith("fix"):
            cats["fixes"].append(f"- {msg} (`{sha}`)")
        elif msg.startswith(("perf", "refactor")):
            cats["perf"].append(f"- {msg} (`{sha}`)")
        else:
            cats["others"].append(f"- {msg} (`{sha}`)")
    return cats


def suggest_bump(cats: dict[str, list[str]]) -> str:
    if cats["breaking"]:
        return "MAJOR"
    if cats["features"]:
        return "MINOR"
    return "PATCH"


def generate_markdown(version: str, cats: dict[str, list[str]]) -> str:
    today = date.today().isoformat()
    lines = [f"## [v{version}] - {today}", ""]
    sections = (
        ("breaking", "### Breaking Changes"),
        ("features", "### Features"),
        ("fixes", "### Bug Fixes"),
        ("perf", "### Performance & Refactoring"),
    )
    for key, heading in sections:
        if cats[key]:
            lines.append(heading)
            lines.extend(cats[key])
            lines.append("")
    return "\n".join(lines).strip()


def insert_entry(existing: str, entry: str) -> str:
    """Insert new release section before the first existing H2/H3 semver heading."""
    lines = existing.splitlines(keepends=True)
    for idx, line in enumerate(lines):
        if ENTRY_HEADING.match(line):
            head = "".join(lines[:idx])
            tail = "".join(lines[idx:])
            sep = "" if head.endswith("\n\n") or not head.strip() else "\n"
            return f"{head}{sep}{entry.rstrip()}\n\n{tail}"
    return existing.rstrip() + "\n\n" + entry.rstrip() + "\n"


def _read_version_file(path: pathlib.Path) -> str:
    match = SEMVER.search(path.read_text(encoding="utf-8", errors="replace"))
    return match.group(0) if match else ""


def cmd_changelog(args: argparse.Namespace) -> int:
    cwd = pathlib.Path(args.global_cwd).resolve() if getattr(args, "global_cwd", None) else pathlib.Path.cwd()
    version = args.version.lstrip("v")
    if not SEMVER.fullmatch(version):
        print(f"[ERROR] Invalid semver version: {args.version}", file=sys.stderr)
        return 2

    if args.version_file:
        vf = pathlib.Path(args.version_file)
        if not vf.is_absolute():
            vf = cwd / vf
        if not vf.is_file():
            print(f"[ERROR] Version file not found: {vf}", file=sys.stderr)
            return 2
        declared = _read_version_file(vf)
        if declared and declared != version:
            print(f"[WARN] Version file {vf.name} declares {declared}, requested {version}", file=sys.stderr)

    base_tag, rev_range = _commit_range(cwd)
    cats = parse_commits(cwd, rev_range)
    bump = suggest_bump(cats)
    entry = generate_markdown(version, cats)

    print(f"[CHANGELOG] range={rev_range} (base={base_tag}) suggested_bump={bump}")
    if not args.write:
        print(entry)
        return 0

    cl_path = cwd / "CHANGELOG.md"
    if cl_path.is_file():
        updated = insert_entry(cl_path.read_text(encoding="utf-8", errors="replace"), entry)
    else:
        updated = f"# Changelog\n\n{entry}\n"
    write_text(cl_path, updated, dry_run=False)
    print(f"[OK] Updated {cl_path.name} with v{version}.")
    return 0
