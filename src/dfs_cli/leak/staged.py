"""Staged pre-commit anti-leak check (`dfs-cli leak-check --staged`)."""
from __future__ import annotations

import pathlib
import subprocess
import sys

from ..common.gitops import run_git
from .patterns import (
    Allowlist,
    detect_magic_header,
    is_private_path,
    is_sensitive_filename,
    scan_text_line,
)


def _staged_paths(root: pathlib.Path) -> list[str] | None:
    proc = subprocess.run(
        ["git", "-C", str(root), "diff", "--cached", "--name-only", "-z", "--diff-filter=ACMR"],
        capture_output=True,
        check=False,
    )
    if proc.returncode != 0:
        return None
    return [raw.decode("utf-8", errors="replace") for raw in proc.stdout.split(b"\x00") if raw]


def _read_staged_blobs(root: pathlib.Path, paths: list[str]) -> dict[str, bytes] | None:
    if not paths:
        return {}
    request = ("\n".join(f":{p}" for p in paths) + "\n").encode("utf-8")
    proc = subprocess.run(
        ["git", "-C", str(root), "cat-file", "--batch"],
        input=request,
        capture_output=True,
        check=False,
    )
    if proc.returncode != 0:
        return None
    out = proc.stdout
    blobs: dict[str, bytes] = {}
    pos = 0
    for rel in paths:
        nl = out.find(b"\n", pos)
        if nl < 0:
            break
        header = out[pos:nl].decode("utf-8", errors="replace").split()
        pos = nl + 1
        if len(header) < 3:
            continue
        size = int(header[2])
        blobs[rel] = out[pos : pos + size]
        pos += size + 1
    return blobs


def _lf_pinned_scripts(root: pathlib.Path, paths: list[str]) -> set[str]:
    candidates = [p for p in paths if p.startswith(".githooks/") or p.endswith((".sh", ".bash"))]
    if not candidates:
        return set()
    payload = ("\0".join(candidates) + "\0").encode("utf-8")
    proc = subprocess.run(
        ["git", "-C", str(root), "check-attr", "--stdin", "-z", "eol"],
        input=payload,
        capture_output=True,
        check=False,
    )
    pinned: set[str] = {p for p in candidates if p.startswith(".githooks/")}
    if proc.returncode != 0:
        return pinned
    parts = proc.stdout.split(b"\x00")
    for idx in range(0, len(parts) - 2, 3):
        p = parts[idx].decode("utf-8", errors="replace")
        val = parts[idx + 2].decode("utf-8", errors="replace")
        if val == "lf":
            pinned.add(p)
    return pinned


def run_staged_check(root: pathlib.Path, allowlist: Allowlist) -> int:
    """Scan staged paths and blobs for secrets, private zones, magic headers, EOL, and host paths."""
    if run_git(root, "rev-parse", "--is-inside-work-tree").returncode != 0:
        print(f"[ERROR] leak-check --staged requires a git repository: {root}", file=sys.stderr)
        return 2

    paths = _staged_paths(root)
    if paths is None:
        print("[ERROR] failed to enumerate staged paths.", file=sys.stderr)
        return 2
    if not paths:
        print("[PASS] leak-check (--staged): 0 staged files.")
        return 0

    blobs = _read_staged_blobs(root, paths)
    if blobs is None:
        print("[ERROR] failed to read staged blobs via git cat-file --batch.", file=sys.stderr)
        return 2

    findings: list[str] = []
    lf_scripts = _lf_pinned_scripts(root, paths)

    for rel in paths:
        if allowlist.path_exempt(rel):
            continue
        if is_private_path(rel):
            findings.append(f"[PRIVATE] {rel}: private runtime/vault path must not be committed")
            continue
        if is_sensitive_filename(rel):
            findings.append(f"[NAME] {rel}: sensitive credential or key file")

        if rel in lf_scripts:
            disk = root / rel
            if disk.is_file() and b"\r" in disk.read_bytes():
                findings.append(f"[EOL] {rel}: CRLF in executable hook/script (must be LF)")

        blob = blobs.get(rel, b"")
        magic = detect_magic_header(rel, blob[:64])
        if magic:
            findings.append(f"[MAGIC] {rel}: {magic}")
            continue

        if b"\x00" in blob[:8192]:
            continue

        text = blob.decode("utf-8", errors="replace")
        for lineno, line in enumerate(text.splitlines(), 1):
            hit = scan_text_line(line, allowlist)
            if hit:
                tag, label = hit
                findings.append(f"[{tag}] {rel}:{lineno}: {label}")

    if findings:
        print(f"[LEAK_BLOCK] Staged anti-leak check blocked commit ({len(findings)} finding(s)):", file=sys.stderr)
        for item in findings[:100]:
            print(f"  - {item}", file=sys.stderr)
        if len(findings) > 100:
            print(f"  ... ({len(findings)} total findings; showing first 100)", file=sys.stderr)
        print("Remove the sensitive content, or add '# dfs-leak-ignore' / .dfs/leak-allowlist for false positives.", file=sys.stderr)
        return 1

    print(f"[PASS] leak-check (--staged): verified {len(paths)} staged file(s).")
    return 0
